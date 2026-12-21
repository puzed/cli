package wireguard

import (
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	private, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if derived, err := PublicKeyOf(private); err != nil || derived != public || private == public {
		t.Fatalf("PublicKeyOf = %q, %v; want %q", derived, err, public)
	}
	config := FillPrivateKey("[Interface]\nPrivateKey = "+PrivateKeyPlaceholder+"\nAddress = 10.200.0.2/32\n", private)
	if strings.Contains(config, PrivateKeyPlaceholder) {
		t.Fatalf("placeholder left in:\n%s", config)
	}
	for _, text := range []string{config, private, "  " + private + "\n"} {
		if got, err := PrivateKeyFromConfig(text); err != nil || got != private {
			t.Fatalf("PrivateKeyFromConfig(%q) = %q, %v", text, got, err)
		}
	}
	// RFC 7748 §6.1, Alice's keys.
	if got, err := PublicKeyOf("dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo="); err != nil || got != "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=" {
		t.Fatalf("RFC 7748 vector = %q, %v", got, err)
	}
}

func TestBadKeysAreRefused(t *testing.T) {
	for _, text := range []string{"", "[Interface]\n", "PrivateKey = short", "PrivateKey = " + strings.Repeat("!", 44)} {
		if _, err := PrivateKeyFromConfig(text); err == nil {
			t.Fatalf("PrivateKeyFromConfig(%q) succeeded", text)
		}
	}
}
