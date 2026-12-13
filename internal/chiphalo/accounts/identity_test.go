package accounts

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func identityToken(sub, email, user string) string {
	claims, _ := json.Marshal(map[string]any{"sub": sub, "email": email, "https://api.openai.com/auth": map[string]any{"chatgpt_user_id": user, "user_id": user}})
	return "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"
}

func TestIdentityIgnoresLoginConnectionButNotMember(t *testing.T) {
	current := map[string]any{"email": "Owner@example.com", "account_id": "team", "id_token": identityToken("google-oauth2|1", "owner@example.com", "user-A")}
	sameMember := map[string]any{"email": "owner@example.com", "account_id": "team", "id_token": identityToken("auth0|9", "owner@example.com", "user-A")}
	if got := IdentityDifference(current, sameMember); got != "" {
		t.Fatalf("login connection change rejected: %q", got)
	}
	a, errA := credentialIdentity(current)
	b, errB := credentialIdentity(sameMember)
	if errA != nil || errB != nil || a != b {
		t.Fatal("same OpenAI member produced different registry identities")
	}
	cases := map[string]map[string]any{
		"email":     {"email": "other@example.com", "account_id": "team", "id_token": identityToken("google-oauth2|2", "other@example.com", "user-B")},
		"workspace": {"email": "owner@example.com", "account_id": "personal", "id_token": identityToken("google-oauth2|1", "owner@example.com", "user-A")},
		"member":    {"email": "owner@example.com", "account_id": "team", "id_token": identityToken("google-oauth2|1", "owner@example.com", "user-C")},
		"token":     {"email": "", "account_id": "team"},
	}
	for want, replacement := range cases {
		if got := IdentityDifference(current, replacement); got != want {
			t.Fatalf("difference %q, want %q", got, want)
		}
	}
	legacy := map[string]any{"email": "owner@example.com", "account_id": "team", "id_token": "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"auth0|x","email":"owner@example.com"}`)) + ".sig"}
	if subject, err := memberSubject(legacy, "owner@example.com"); err != nil || subject != "auth0|x" {
		t.Fatal("tokens without an OpenAI user ID must fall back to sub")
	}
}
