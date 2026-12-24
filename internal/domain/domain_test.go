package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseName(t *testing.T) {
	good := map[string]string{
		" report.pdf ":           "report.pdf",
		"한글 파일.md":               "한글 파일.md",
		"\u1112\u1161\u11ab.txt": "한.txt", // NFD -> NFC
		".env":                   ".env",
	}
	for in, want := range good {
		got, err := ParseName(in)
		if err != nil || string(got) != want {
			t.Errorf("ParseName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", ".", "..", "a/b", `a\b`, "a\x00b", "a\nb", strings.Repeat("x", 256), "\xff"} {
		if _, err := ParseName(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseName(%q) err = %v; want ErrInvalid", in, err)
		}
	}
}

func TestWithSuffix(t *testing.T) {
	if got := Name("a.tar.gz").WithSuffix(2); got != "a.tar (2).gz" {
		t.Errorf("got %q", got)
	}
	if got := Name(".env").WithSuffix(1); got != ".env (1)" {
		t.Errorf("got %q", got)
	}
}

func TestParseSlug(t *testing.T) {
	for _, ok := range []string{"docs", "my-files-2026", "abc"} {
		if _, err := ParseSlug(ok); err != nil {
			t.Errorf("ParseSlug(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ab", "-abc", "Docs", "a b c", "a/b", "한글주소", strings.Repeat("a", 65)} {
		if _, err := ParseSlug(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseSlug(%q) err = %v", bad, err)
		}
	}
}

func TestCanRead(t *testing.T) {
	file, folder, root := Node{ID: "a"}, Node{ID: "b"}, Node{ID: RootID}
	ch := []Node{file, folder, root}
	admin := Principal{Kind: PrincipalAdmin}
	guest := func(root NodeID) Principal { return Principal{Kind: PrincipalShareGuest, ShareRoot: root} }

	if CanRead(Anonymous(), ch) {
		t.Error("nothing is readable without a login or a share link")
	}
	if !CanRead(admin, ch) || CanRead(admin, nil) {
		t.Error("admin reads every existing node")
	}
	if !CanRead(guest("a"), ch) || !CanRead(guest("b"), ch) || !CanRead(guest(RootID), ch) {
		t.Error("a guest reads the shared node and everything below it")
	}
	if CanRead(guest("zzz"), ch) {
		t.Error("a guest must not read outside the share")
	}
	if CanRead(guest("a"), []Node{folder, root}) {
		t.Error("a share of a file must not open its folder")
	}

	now := time.Now()
	folder.TrashedAt = &now
	trashed := []Node{file, folder, root}
	if CanRead(guest("a"), trashed) {
		t.Error("trash hides nodes from guests")
	}
	if !CanRead(admin, trashed) {
		t.Error("admin should still read trashed nodes")
	}
}
