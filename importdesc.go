package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// parseDescriptions reads descriptions to import: a JSON object, error => description (the
// format of errors_override.json of the documentation generator of core.telegram.org).
// Everything is checked here, so a bad file changes nothing. The errors are returned sorted.
func parseDescriptions(r io.Reader) ([]descRow, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	// encoding/json would replace it silently.
	if !utf8.Valid(b) {
		return nil, errors.New("invalid UTF-8")
	}
	// Token by token: decoding into a map would silently keep the last of the duplicate keys.
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil {
		return nil, err
	} else if t != json.Delim('{') {
		return nil, errors.New("want a JSON object, error => description")
	}
	var out []descRow
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name := t.(string)
		if t, err = dec.Token(); err != nil {
			return nil, err
		}
		desc, ok := t.(string)
		if !ok {
			return nil, fmt.Errorf("%s: the description isn't a string", name)
		}
		// As maintain does.
		name = sanitize(name)
		desc = strings.ReplaceAll(desc, "](/", "](https://core.telegram.org/")
		switch key := strings.ToUpper(name); {
		case name == "" || strings.TrimSpace(name) != name:
			return nil, fmt.Errorf("%q: invalid error", name)
		case utf8.RuneCountInString(name) > 255:
			return nil, fmt.Errorf("%s: error longer than 255 characters", name)
		case seen[key]:
			return nil, fmt.Errorf("%s: described more than once", name)
		// "0" is a missing description too, see maintain.
		case strings.TrimSpace(desc) == "" || desc == "0":
			return nil, fmt.Errorf("%s: empty description", name)
		case utf8.RuneCountInString(desc) > 1024:
			return nil, fmt.Errorf("%s: description longer than 1024 characters", name)
		default:
			seen[key] = true
		}
		out = append(out, descRow{name, sql.NullString{String: desc, Valid: true}})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON object")
	}
	slices.SortFunc(out, func(a, b descRow) int { return strings.Compare(a.Error, b.Error) })
	return out, nil
}

// importDescriptions adds descs to the database, or replaces the descriptions it already has,
// all of them or none, and logs each change. With dryRun it only logs them.
func importDescriptions(ctx context.Context, st *Store, descs []descRow, dryRun bool, log io.Writer) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var added, changed, unchanged int
	var unreported []string
	for _, d := range descs {
		var old sql.NullString
		err := tx.QueryRowContext(ctx, "SELECT description FROM error_descriptions WHERE error = ?", d.Error).Scan(&old)
		switch {
		case errors.Is(err, sql.ErrNoRows) || err == nil && old.String == "":
			added++
			fmt.Fprintf(log, "+ %s: %s\n", d.Error, d.Description.String)
		case err != nil:
			return err
		case old == d.Description:
			unchanged++
		default:
			changed++
			fmt.Fprintf(log, "~ %s: %s\n  was: %s\n", d.Error, d.Description.String, old.String)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO error_descriptions (error, description) VALUES (?, ?) ON CONFLICT (error) DO UPDATE SET description = excluded.description", d.Error, d.Description); err != nil {
			return fmt.Errorf("%s: %w", d.Error, err)
		}
		if _, global := globalCodes.Get(d.Error); !global {
			var reported bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM errors WHERE error = ?)", d.Error).Scan(&reported); err != nil {
				return err
			}
			if !reported {
				unreported = append(unreported, d.Error)
			}
		}
	}
	if len(unreported) > 0 {
		fmt.Fprintf(log, "Never reported, not exported to core.json's errors and deleted by maintain until they are: %s\n", strings.Join(unreported, ", "))
	}
	fmt.Fprintf(log, "%d added, %d changed, %d unchanged\n", added, changed, unchanged)
	if dryRun {
		fmt.Fprintln(log, "Dry run: nothing was written")
		return nil
	}
	return tx.Commit()
}
