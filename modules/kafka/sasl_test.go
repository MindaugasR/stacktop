package kafka

import (
	"crypto/sha256"
	"errors"
	"testing"
)

// The exchange of RFC 7677 section 3 (SCRAM-SHA-256, user "user", password "pencil").
func TestScramSHA256AgainstRFC7677(t *testing.T) {
	step := 0
	round := func(in []byte) ([]byte, error) {
		step++
		switch step {
		case 1:
			if string(in) != "n,,n=user,r=rOprNGfwEbeRWgbNEkqO" {
				t.Errorf("client first: %s", in)
			}
			return []byte("r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"), nil
		case 2:
			if string(in) != "c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,p=dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ=" {
				t.Errorf("client final: %s", in)
			}
			return []byte("v=6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4="), nil
		}
		return nil, errors.New("too many rounds")
	}
	if err := scramWith(round, sha256.New, saslConfig{User: "user", Password: "pencil"}, "rOprNGfwEbeRWgbNEkqO"); err != nil {
		t.Fatal(err)
	}
}

func TestScramRejectsAServerThatDoesNotKnowThePassword(t *testing.T) {
	step := 0
	round := func([]byte) ([]byte, error) {
		step++
		if step == 1 {
			return []byte("r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"), nil
		}
		return []byte("v=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="), nil
	}
	if err := scramWith(round, sha256.New, saslConfig{User: "user", Password: "pencil"}, "rOprNGfwEbeRWgbNEkqO"); err == nil {
		t.Error("a wrong server signature must fail the login")
	}
	// a server that does not echo our nonce is not answering our request
	bad := func([]byte) ([]byte, error) { return []byte("r=otherNonce,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"), nil }
	if err := scramWith(bad, sha256.New, saslConfig{User: "user", Password: "pencil"}, "rOprNGfwEbeRWgbNEkqO"); err == nil {
		t.Error("a foreign nonce must fail")
	}
}

func TestMechanismSpellingsAndUserEscaping(t *testing.T) {
	for in, want := range map[string]string{"plain": "PLAIN", "scram_sha_256": "SCRAM-SHA-256", " SCRAM-SHA-512 ": "SCRAM-SHA-512", "": ""} {
		if got, err := normalizeMechanism(in); err != nil || got != want {
			t.Errorf("%q -> %q, %v", in, got, err)
		}
	}
	if _, err := normalizeMechanism("GSSAPI"); err == nil {
		t.Error("GSSAPI is not supported")
	}
	if got := scramName("a=b,c"); got != "a=3Db=2Cc" {
		t.Errorf("escaped %q", got)
	}
}
