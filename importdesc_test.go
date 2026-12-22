package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestParseDescriptions(t *testing.T) {
	descs, err := parseDescriptions(strings.NewReader(`{"ZED_INVALID": "Zed.", "WAIT_X": "Wait %d, see [this](/api/x) and [that](https://a.b/c)."}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(descs) != 2 || descs[0].Error != "WAIT_%d" || descs[1].Error != "ZED_INVALID" ||
		descs[0].Description.String != "Wait %d, see [this](https://core.telegram.org/api/x) and [that](https://a.b/c)." {
		t.Errorf("got %v", descs)
	}
	for name, in := range map[string]string{
		"not JSON":         `nope`,
		"truncated":        `{"A": "b"`,
		"list":             `["A"]`,
		"null":             `null`,
		"trailing data":    `{"A": "b"} {}`,
		"not a string":     `{"A": 1}`,
		"null description": `{"A": null}`,
		"nested":           `{"A": {"B": "c"}}`,
		"empty":            `{"A": " "}`,
		"zero":             `{"A": "0"}`,
		"empty error":      `{"": "b"}`,
		"spaces":           `{" A": "b"}`,
		"duplicate":        `{"A": "b", "A": "c"}`,
		"other case":       `{"A": "b", "a": "c"}`,
		"same sanitized":   `{"WAIT_1": "b", "WAIT_2": "c"}`,
		"long error":       `{"` + strings.Repeat("A", 256) + `": "b"}`,
		"long description": `{"A": "` + strings.Repeat("é", 1025) + `"}`,
		"invalid UTF-8":    "{\"A\": \"\xff\"}",
	} {
		if got, err := parseDescriptions(strings.NewReader(in)); err == nil {
			t.Errorf("%s: want an error, got %v", name, got)
		}
	}
	if _, err := parseDescriptions(strings.NewReader(`{"A": "` + strings.Repeat("é", 1024) + `"}`)); err != nil {
		t.Errorf("1024 characters: %v", err)
	}
}

func TestImportDescriptions(t *testing.T) {
	st := newStore(t, true)
	ctx := context.Background()
	sums := func() string {
		s, err := st.Sums(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, x := range s {
			b.WriteString(x.String() + "\n")
		}
		return b.String()
	}
	const file = `{
		"chat_id_invalid": "New text.",
		"PEER_ID_INVALID": "The provided peer id is invalid",
		"INTERNAL_THING": "Had a NULL description.",
		"USER_BOT_INVALID": "Reported, not described.",
		"SESSION_EXPIRED": "Global.",
		"NEVER_SEEN": "Not reported."
	}`
	descs, err := parseDescriptions(strings.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	const want = `+ INTERNAL_THING: Had a NULL description.
+ NEVER_SEEN: Not reported.
+ SESSION_EXPIRED: Global.
+ USER_BOT_INVALID: Reported, not described.
~ chat_id_invalid: New text.
  was: The provided chat id is invalid.
Never reported, not exported to core.json's errors and deleted by maintain until they are: NEVER_SEEN
4 added, 1 changed, 1 unchanged
`
	before := sums()
	var log bytes.Buffer
	if err := importDescriptions(ctx, st, descs, true, &log); err != nil {
		t.Fatal(err)
	}
	if log.String() != want+"Dry run: nothing was written\n" {
		t.Errorf("dry run:\n%s\nwant:\n%s", log.String(), want)
	}
	if after := sums(); after != before {
		t.Errorf("the dry run changed the database:\n%s\nwas:\n%s", after, before)
	}
	log.Reset()
	if err := importDescriptions(ctx, st, descs, false, &log); err != nil {
		t.Fatal(err)
	}
	if log.String() != want {
		t.Errorf("import:\n%s\nwant:\n%s", log.String(), want)
	}
	rows, err := st.Descriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Error] = r.Description.String
	}
	for e, d := range map[string]string{
		"CHAT_ID_INVALID": "New text.", // the case of the error is kept
		"INTERNAL_THING":  "Had a NULL description.",
		"NEVER_SEEN":      "Not reported.",
		"MESSAGE_EMPTY":   "Café — the message is empty 😀", // not in the file
	} {
		if got[e] != d {
			t.Errorf("%s: %q, want %q", e, got[e], d)
		}
	}
	if len(got) != 15 {
		t.Errorf("%d descriptions: %v", len(got), got)
	}
	log.Reset()
	if err := importDescriptions(ctx, st, descs, false, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(log.String(), "0 added, 0 changed, 6 unchanged\n") {
		t.Errorf("second import:\n%s", log.String())
	}
}
