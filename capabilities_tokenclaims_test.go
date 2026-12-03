package shnsdk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The library declares the token claims it understands, and they are tokens
// a declaration may carry.
func TestSupportedTokenClaims(t *testing.T) {
	got := SupportedTokenClaims()
	if !slices.Equal(got, []string{"custodian"}) || TokenClaimCustodian != "custodian" {
		t.Fatalf("SupportedTokenClaims() = %q, TokenClaimCustodian = %q", got, TokenClaimCustodian)
	}
	if err := checkDeclaredTokenClaims(got); err != nil {
		t.Fatalf("the library's own claims are refused: %v", err)
	}
	got[0] = "changed"
	if SupportedTokenClaims()[0] != TokenClaimCustodian {
		t.Fatal("SupportedTokenClaims returns a list its caller can change")
	}
}

// tokenJSONNames are the JSON names of Token's fields, read from their
// struct tags.
func tokenJSONNames() []string {
	var names []string
	t := reflect.TypeFor[Token]()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// Every claim this library declares it understands is a field Token
// carries: a holder declares a claim only when its Token decodes and
// re-encodes it, so verifying a token that carries it keeps its signed
// bytes. A claim declared without a Token field to carry it fails here.
func TestSupportedTokenClaimsAreTokenFields(t *testing.T) {
	fields := tokenJSONNames()
	if !slices.Contains(fields, "custodian") || !slices.Contains(fields, "operation") {
		t.Fatalf("Token's JSON names read as %q: the tripwire reads no tags", fields)
	}
	for _, claim := range SupportedTokenClaims() {
		if !slices.Contains(fields, claim) {
			t.Errorf("SupportedTokenClaims declares %q, which no Token field carries (Token's JSON names: %q)", claim, fields)
		}
	}
}

// A declaration's token claims round-trip as themselves: absent (nil) is
// omitted and decodes to nil, and an empty list is sent as [] and decodes to
// an empty list. Absent declares none, as empty does, but only empty says so.
func TestCapabilityDeclarationTokenClaimsAbsentAndEmpty(t *testing.T) {
	absent, _ := json.Marshal(CapabilityDeclaration{Legs: []string{}})
	if string(absent) != `{"legs":[]}` {
		t.Fatalf("absent token claims marshalled as %s, want the key omitted", absent)
	}
	var d CapabilityDeclaration
	if err := json.Unmarshal(absent, &d); err != nil || d.TokenClaims != nil {
		t.Fatalf("absent decoded as %#v (%v), want nil", d.TokenClaims, err)
	}
	empty, _ := json.Marshal(CapabilityDeclaration{Legs: []string{}, TokenClaims: []string{}})
	if string(empty) != `{"legs":[],"tokenClaims":[]}` {
		t.Fatalf("empty token claims marshalled as %s, want \"tokenClaims\":[]", empty)
	}
	d = CapabilityDeclaration{}
	if err := json.Unmarshal(empty, &d); err != nil || d.TokenClaims == nil || len(d.TokenClaims) != 0 {
		t.Fatalf("empty decoded as %#v (%v), want a non-nil empty list", d.TokenClaims, err)
	}
}

// DeclareCapabilities sends the token claims it is given, as given, and only
// then; it refuses a set the registry would not hold before anything is sent;
// and a registrar that predates the field answers without it, which is not an
// error: the returned declaration then declares none.
func TestDeclareCapabilitiesTokenClaims(t *testing.T) {
	id, err := GenerateIdentity("h-claims")
	if err != nil {
		t.Fatal(err)
	}
	var sent []byte
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		sent, _ = io.ReadAll(r.Body)
		_, _ = w.Write(sent)
	}))
	defer srv.Close()
	ctx := context.Background()
	stored, err := id.DeclareCapabilities(ctx, srv.Client(), srv.URL, CapabilityDeclaration{Legs: []string{}, RequestFrames: []string{"v1"}, TokenClaims: SupportedTokenClaims()})
	if err != nil || string(sent) != `{"legs":[],"requestFrames":["v1"],"tokenClaims":["custodian"]}` || !slices.Equal(stored.TokenClaims, []string{"custodian"}) {
		t.Fatalf("a set: stored %+v (%v), body %s", stored, err, sent)
	}
	if stored, err := id.DeclareCapabilities(ctx, srv.Client(), srv.URL, CapabilityDeclaration{Legs: []string{}, TokenClaims: []string{}}); err != nil ||
		string(sent) != `{"legs":[],"tokenClaims":[]}` || stored.TokenClaims == nil || len(stored.TokenClaims) != 0 {
		t.Fatalf("an empty set: stored %+v (%v), body %s", stored, err, sent)
	}
	if stored, err := id.DeclareCapabilities(ctx, srv.Client(), srv.URL, CapabilityDeclaration{Legs: []string{}}); err != nil || string(sent) != `{"legs":[]}` || stored.TokenClaims != nil {
		t.Fatalf("no set: stored %+v (%v), body %s, want the key omitted", stored, err, sent)
	}
	before := calls
	for name, claims := range map[string][]string{
		"nine tokens":       {"a", "b", "c", "d", "e", "f", "g", "h", "i"},
		"an upper case":     {"Custodian"},
		"an empty token":    {""},
		"seventeen letters": {"abcdefghijklmnopq"},
		"a hyphen":          {"custodian-v2"},
		"a token twice":     {"custodian", "custodian"},
	} {
		if _, err := id.DeclareCapabilities(ctx, srv.Client(), srv.URL, CapabilityDeclaration{Legs: []string{}, TokenClaims: claims}); err == nil {
			t.Errorf("%s: declared", name)
		}
	}
	if calls != before {
		t.Fatalf("a refused declaration reached the registrar")
	}
	if _, err := id.DeclareCapabilities(ctx, srv.Client(), srv.URL, CapabilityDeclaration{Legs: []string{}, TokenClaims: []string{"a", "b", "c", "d", "e", "f", "g", "abcdefghijklmnop"}}); err != nil {
		t.Fatalf("eight tokens, one of sixteen letters: %v", err)
	}
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"legs":[],"requestFrames":["v1"]}`))
	}))
	defer older.Close()
	if stored, err := id.DeclareCapabilities(ctx, older.Client(), older.URL, CapabilityDeclaration{Legs: []string{}, RequestFrames: []string{"v1"}, TokenClaims: []string{"custodian"}}); err != nil || stored.TokenClaims != nil {
		t.Fatalf("a registrar that predates the field: stored %+v (%v), want no error and no claims", stored, err)
	}
}

// A holder's row carries the token claims its system declared, absent and
// empty distinct on the wire, and DeclaresTokenClaim reads only a declared
// claim: a row that declares none, absent or empty, declares no claim.
func TestHolderTokenClaims(t *testing.T) {
	for _, tc := range []struct {
		name   string
		row    string
		claims []string
		wire   string
		want   bool
	}{
		{"absent", `{"id":"h","role":"facility","encPub":"","signPub":"","baseURL":""}`, nil, ``, false},
		{"null", `{"id":"h","role":"facility","encPub":"","signPub":"","baseURL":"","tokenClaims":null}`, nil, ``, false},
		{"empty", `{"id":"h","role":"facility","encPub":"","signPub":"","baseURL":"","tokenClaims":[]}`, []string{}, `"tokenClaims":[]`, false},
		{"another claim", `{"id":"h","role":"facility","encPub":"","signPub":"","baseURL":"","tokenClaims":["other"]}`, []string{"other"}, `"tokenClaims":["other"]`, false},
		{"custodian", `{"id":"h","role":"facility","encPub":"","signPub":"","baseURL":"","tokenClaims":["other","custodian"]}`, []string{"other", "custodian"}, `"tokenClaims":["other","custodian"]`, true},
	} {
		var h Holder
		if err := json.Unmarshal([]byte(tc.row), &h); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if (h.TokenClaims == nil) != (tc.claims == nil) || !slices.Equal(h.TokenClaims, tc.claims) {
			t.Errorf("%s: decoded %#v, want %#v", tc.name, h.TokenClaims, tc.claims)
		}
		if got := h.DeclaresTokenClaim(TokenClaimCustodian); got != tc.want {
			t.Errorf("%s: Holder.DeclaresTokenClaim(custodian) = %v, want %v", tc.name, got, tc.want)
		}
		if got := (RegistryEntry{TokenClaims: h.TokenClaims}).DeclaresTokenClaim(TokenClaimCustodian); got != tc.want {
			t.Errorf("%s: RegistryEntry.DeclaresTokenClaim(custodian) = %v, want %v", tc.name, got, tc.want)
		}
		out, _ := json.Marshal(h)
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(out, &keys)
		raw, present := keys["tokenClaims"]
		switch {
		case tc.wire == "" && present:
			t.Errorf("%s: re-encoded with tokenClaims %s, want the key omitted", tc.name, raw)
		case tc.wire != "" && `"tokenClaims":`+string(raw) != tc.wire:
			t.Errorf("%s: re-encoded tokenClaims as %s, want %s", tc.name, raw, tc.wire)
		}
	}
	if (Holder{TokenClaims: []string{""}}).DeclaresTokenClaim("") {
		t.Error("the empty claim reads as declared")
	}
}
