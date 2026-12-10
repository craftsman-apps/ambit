package capture

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSecretsMaskEachPattern(t *testing.T) {
	pem := "-----BEGIN RSA PRIVATE KEY-----\\nMIIEowIBAAKCAQEA7vZ0\\nabcdef\\n-----END RSA PRIVATE KEY-----"
	for name, c := range map[string]struct{ in, secret, label string }{
		"aws access key id":    {"key AKIAIOSFODNN7EXAMPLE used", "AKIAIOSFODNN7EXAMPLE", "<CLOUD_ACCESS_KEY>"},
		"aws temporary key id": {"ASIAY34FZKBOKMUTVV7A", "ASIAY34FZKBOKMUTVV7A", "<CLOUD_ACCESS_KEY>"},
		"aws secret, labelled": {`aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY`, "wJalrXUtnFEMI", "<CLOUD_ACCESS_KEY>"},
		"google api key":       {"AIzaSyA-1234567890abcdefghijklmnopqrstuv", "AIzaSyA-1234567890abcdefghijklmnopqrstuv", "<CLOUD_ACCESS_KEY>"},
		"azure account key":    {"AccountKey=Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==", "Eby8vdM02xNOcqFlq", "<CLOUD_ACCESS_KEY>"},
		"private key block":    {`{"key":"` + pem + `"}`, "MIIEowIBAAKCAQEA7vZ0", "<PRIVATE_KEY>"},
		"private key, cut":     {`{"key":"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0B`, "MIIEvQIBADANBgkqhkiG9w0B", "<PRIVATE_KEY>"},
		"bearer token":         {"Authorization: Bearer 3f9a1c7e5b2d4f68a0c1e9b7d3a5f2c4", "3f9a1c7e5b2d4f68a0c1e9b7d3a5f2c4", "<TOKEN>"},
		"jwt":                  {"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r", "eyJhbGciOiJIUzI1NiJ9", "<TOKEN>"},
		"ambit key":            {"use ambit_9fK2pQ7xLm3Vb8TnZc4RsYw1HdGe6JuA please", "ambit_9fK2pQ7xLm3Vb8TnZc4RsYw1HdGe6JuA", "<AMBIT_KEY>"},
		"github token":         {"ghp_16C7e42F292c6912E7710c838347Ae178B4a", "ghp_16C7e42F292c6912E7710c838347Ae178B4a", "<API_KEY>"},
		"slack token":          {"xoxb-1234567890-abcdefghijkl", "xoxb-1234567890", "<API_KEY>"},
		"provider key":         {"sk-ant-api03-AbCdEfGhIjKlMnOpQrStUv", "sk-ant-api03", "<API_KEY>"},
	} {
		got, n, err := Secrets{}.Mask(context.Background(), c.in)
		if err != nil || n == 0 || strings.Contains(got, c.secret) || !strings.Contains(got, c.label) {
			t.Errorf("%s: Mask(%q) = %q, %d, %v", name, c.in, got, n, err)
		}
	}
}

func TestSecretsLeaveOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		`{"role":"user","content":"Please summarise the bearer of the ticket and the key points. The sk-learn docs are fine."}`,
		"BEGIN the build; PRIVATE members only", "the ambit_ prefix is ours", "AKIA is a prefix", "ghp_short",
	} {
		if got, n, _ := (Secrets{}).Mask(context.Background(), s); got != s || n != 0 {
			t.Errorf("Mask(%q) = %q, %d", s, got, n)
		}
	}
}

type failing struct{}

func (failing) Mask(context.Context, string) (string, int, error) {
	return "", 0, errors.New("presidio down")
}

func TestBothFailsClosed(t *testing.T) {
	if _, _, err := (Both{Personal: failing{}}).Mask(context.Background(), "x"); err == nil {
		t.Fatal("a failing personal masker did not fail the mask")
	}
	if _, _, err := (Both{}).Mask(context.Background(), "x"); err == nil {
		t.Fatal("no masker did not fail the mask")
	}
}

func TestSecretsFindATokenAfterAnEscapedLineBreak(t *testing.T) {
	in := `{"content":"curl -H 'Authorization: Bearer\n3f9a1c7e5b2d4f68a0c1e9b7d3a5f2c4' and \"aws_secret_access_key\": \"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\""}`
	got, n, _ := Secrets{}.Mask(context.Background(), in)
	if n != 2 || strings.Contains(got, "3f9a1c7e5b2d") || strings.Contains(got, "wJalrXUtnFEMI") {
		t.Fatalf("Mask = %q, %d", got, n)
	}
}

// A key must not reach the personal-data masker (Presidio may log what it is sent).
func TestBothMasksSecretsBeforePersonalData(t *testing.T) {
	var seen string
	b := Both{Personal: masker(func(s string) (string, int, error) { seen = s; return s, 0, nil })}
	if _, _, err := b.Mask(context.Background(), "key AKIAIOSFODNN7EXAMPLE for user01@acme.com"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seen, "AKIA") || !strings.Contains(seen, "<CLOUD_ACCESS_KEY>") {
		t.Fatalf("the personal masker was sent %q", seen)
	}
}
