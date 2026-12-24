package crypto

import "testing"

func TestArgon2(t *testing.T) {
	h := Argon2{}
	hash, err := h.Hash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !h.Verify("correct horse", hash) {
		t.Error("the right password must verify")
	}
	if h.Verify("wrong", hash) {
		t.Error("a wrong password must not verify")
	}
	for _, bad := range []string{"", "plain", "$argon2id$v=19$m=65536,t=2,p=2$$", "$argon2id$v=19$m=99999999,t=2,p=2$AAAA$AAAA"} {
		if h.Verify("", bad) || h.Verify("x", bad) {
			t.Errorf("malformed hash %q must never verify", bad)
		}
	}
	other, _ := h.Hash("correct horse")
	if other == hash {
		t.Error("hashes must be salted")
	}
}

func TestSecrets(t *testing.T) {
	s := Secrets{}
	if a, b := s.NewID(), s.NewID(); a == b || len(a) != 32 {
		t.Errorf("ids: %q %q", a, b)
	}
	if a, b := s.NewToken(), s.NewToken(); a == b || len(a) != 43 {
		t.Errorf("tokens: %q %q", a, b)
	}
	if s.HashToken("a") == s.HashToken("b") || s.HashToken("a") != s.HashToken("a") {
		t.Error("token hashing is broken")
	}
}
