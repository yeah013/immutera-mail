package mailcrypto

import (
	"crypto/x509"
	"strings"
	"testing"
	"time"

	pgp "github.com/ProtonMail/go-crypto/openpgp"
)

func TestSMIMESignEncryptDecrypt(t *testing.T) {
	alice, err := GenerateSMIME("Alice", "alice@example.test", 365)
	if err != nil {
		t.Fatalf("gen alice: %v", err)
	}
	bob, err := GenerateSMIME("Bob", "bob@example.test", 365)
	if err != nil {
		t.Fatalf("gen bob: %v", err)
	}
	identAlice, err := LoadSMIMEIdentity(alice.CertPEM, alice.PrivatePEM)
	if err != nil {
		t.Fatalf("load alice: %v", err)
	}
	identBob, err := LoadSMIMEIdentity(bob.CertPEM, bob.PrivatePEM)
	if err != nil {
		t.Fatalf("load bob: %v", err)
	}
	msg := Message{
		From: "alice@example.test", FromName: "Alice", To: []string{"bob@example.test"},
		Subject: "机密合同", Text: "第一行\n第二行", Date: time.Now(), MessageID: "<test@example.test>",
		Attachments: []Attachment{{Name: "note.txt", Type: "text/plain", Data: []byte("attachment body")}},
	}
	raw, err := Compose(msg, Options{Protocol: "smime", Sign: true, Encrypt: true, SMIMESigner: identAlice, SMIMERecipients: []*x509.Certificate{bob.Cert}})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	if !strings.Contains(string(raw), "application/pkcs7-mime") {
		t.Fatalf("missing smime header: %s", string(raw[:400]))
	}
	res, err := DecryptAndVerify(raw, identBob, nil, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !res.Encrypted || !res.Signed || res.SignatureStatus != "valid_untrusted" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Text, "第一行") {
		t.Fatalf("text not recovered: %q", res.Text)
	}
	if res.SignerEmail != "alice@example.test" {
		t.Fatalf("signer email wrong: %q", res.SignerEmail)
	}
}

func TestPGPSignEncryptDecrypt(t *testing.T) {
	alice, err := GeneratePGP("Alice", "alice@example.test", 0)
	if err != nil {
		t.Fatalf("gen alice: %v", err)
	}
	bob, err := GeneratePGP("Bob", "bob@example.test", 0)
	if err != nil {
		t.Fatalf("gen bob: %v", err)
	}
	msg := Message{From: "alice@example.test", To: []string{"bob@example.test"}, Subject: "PGP test", Text: "hello pgp", Date: time.Now(), MessageID: "<pgp@example.test>"}
	raw, err := Compose(msg, Options{Protocol: "pgp", Sign: true, Encrypt: true, PGPSigner: alice, PGPRecipients: []*pgp.Entity{bob.Entity}})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	if !strings.Contains(string(raw), "multipart/encrypted") {
		t.Fatalf("missing pgp encrypted part")
	}
	res, err := DecryptAndVerify(raw, nil, bob, pgp.EntityList{alice.Entity})
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !res.Encrypted || !res.Signed || res.SignatureStatus != "valid" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Text, "hello pgp") {
		t.Fatalf("text not recovered: %q", res.Text)
	}
	if res.SignerEmail != "alice@example.test" {
		t.Fatalf("signer wrong: %q", res.SignerEmail)
	}
}
