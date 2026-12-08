package xirc

import (
	"testing"
)

// Test vector from RFC 7677, section 3.
func TestSCRAMSHA256RFC7677(t *testing.T) {
	c, err := NewSCRAMClient(SCRAMSHA256, "user", "pencil")
	if err != nil {
		t.Fatal(err)
	}
	c.nonce = "rOprNGfwEbeRWgbNEkqO"

	mech, ir, err := c.Start()
	if err != nil || mech != "SCRAM-SHA-256" || string(ir) != "n,,n=user,r=rOprNGfwEbeRWgbNEkqO" {
		t.Fatalf("Start() = %q, %q, %v", mech, ir, err)
	}
	resp, err := c.Next([]byte("r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"))
	want := "c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,p=dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ="
	if err != nil || string(resp) != want {
		t.Fatalf("client final = %q, %v; want %q", resp, err, want)
	}
	if _, err := c.Next([]byte("v=6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=")); err != nil {
		t.Fatalf("server final: %v", err)
	}
}

func TestSCRAMRejectsBadServer(t *testing.T) {
	start := func() *SCRAMClient {
		c, err := NewSCRAMClient(SCRAMSHA512, "a=b,c", "pw")
		if err != nil {
			t.Fatal(err)
		}
		c.nonce = "abc"
		_, ir, _ := c.Start()
		if string(ir) != "n,,n=a=3Db=2Cc,r=abc" {
			t.Fatalf("initial response %q", ir)
		}
		return c
	}
	for _, serverFirst := range []string{
		"r=xyz123,s=c2FsdA==,i=4096", // nonce not extended from ours
		"r=abc,s=c2FsdA==,i=4096",    // nonce not extended at all
		"r=abcd,s=,i=4096",
		"r=abcd,s=c2FsdA==,i=0",
		"r=abcd,s=c2FsdA==,i=99999999",
		"e=unknown-user",
		"m=ext,r=abcd,s=c2FsdA==,i=4096",
	} {
		if _, err := start().Next([]byte(serverFirst)); err == nil {
			t.Errorf("server first %q: want an error", serverFirst)
		}
	}
	c := start()
	if _, err := c.Next([]byte("r=abcd,s=c2FsdA==,i=16")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Next([]byte("v=AAAA")); err == nil {
		t.Error("wrong server signature: want an error")
	}
	if _, err := NewSCRAMClient("SCRAM-SHA-1", "a", "b"); err == nil {
		t.Error("SCRAM-SHA-1: want an error")
	}
}
