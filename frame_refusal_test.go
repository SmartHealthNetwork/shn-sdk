package shnsdk

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

// v1200FrameHeaderNames is the allowlist shn-sdk v1.20.0 decodes: everything
// before refusal.
var v1200FrameHeaderNames = foldedFrameHeaderNames("Content-Type", FrameHeaderContractVersion, FrameHeaderOperation,
	FrameHeaderETag, FrameHeaderLastModified, FrameHeaderRetryAfter,
	FrameHeaderOperationSubpath, FrameHeaderOperationBase, FrameHeaderOperationAddressTags,
	FrameHeaderReadPath, FrameHeaderTaskLocation, FrameHeaderCDSService,
	FrameHeaderSubscriptionEndpoint, FrameHeaderSubscriptionChannel, FrameHeaderStatedBase, FrameHeaderSubscriptionRequest,
	FrameHeaderSubscriptionLocation, FrameHeaderIfMatch, FrameHeaderPrefer,
	FrameHeaderAccept, FrameHeaderFormat, FrameHeaderEdited)

// refusal crosses the seal as sent, under its one wire spelling whatever
// spelling it was given in, on a refusal's answer frame: the frame carries the
// value, and ParseFrameRefusal judges it.
func TestFrameRefusal_RoundTripsAsSent(t *testing.T) {
	for _, rule := range FrameRefusalRules() {
		for _, name := range []string{FrameHeaderRefusal, "Refusal", "REFUSAL"} {
			frame, err := EncodeHTTPFrameHeaders(403, map[string]string{"Content-Type": "application/json", name: rule}, []byte(`{"error":"x"}`))
			if err != nil {
				t.Fatalf("encode %s %q: %v", name, rule, err)
			}
			if !bytes.Contains(frame, []byte(`"`+FrameHeaderRefusal+`":`)) {
				t.Fatalf("encode %s: the header segment %q does not spell it %s", name, frame, FrameHeaderRefusal)
			}
			hdr, _, err := DecodeHTTPFrame(frame)
			if err != nil || hdr.Status != 403 || hdr.Headers[FrameHeaderRefusal] != rule || len(hdr.Headers) != 2 {
				t.Fatalf("decode %s %q: %v %d %q", name, rule, err, hdr.Status, hdr.Headers)
			}
		}
	}
}

// A value the frame's JSON would change is refused where it is made, so a
// requester's gateway never reads a rule other than the one framed.
func TestFrameRefusal_RefusesAValueTheFrameWouldChange(t *testing.T) {
	for _, v := range []string{"authority\r\nX-Injected: 1", "authority\x00", "authority\x7f", "authority\xff", "\xff"} {
		if _, err := EncodeHTTPFrameHeaders(403, map[string]string{FrameHeaderRefusal: v}, nil); !errors.Is(err, ErrFrameHeaderValue) {
			t.Fatalf("%q: %v, want ErrFrameHeaderValue", v, err)
		}
	}
}

// Given twice, under two spellings, it is refused where it is made, and a
// frame that carries it twice is not read.
func TestFrameRefusal_GivenTwice(t *testing.T) {
	if _, err := EncodeHTTPFrameHeaders(403, map[string]string{FrameHeaderRefusal: "authority", "Refusal": "consent"}, nil); !errors.Is(err, ErrFrameHeaderDuplicate) {
		t.Fatalf("encode twice: %v, want ErrFrameHeaderDuplicate", err)
	}
	frame := mustEncodeRawFrame(t, `{"status":403,"headers":{"refusal":"authority","REFUSAL":"consent"}}`, nil)
	if _, _, err := DecodeHTTPFrame(frame); !errors.Is(err, ErrFrameHeaderDuplicate) {
		t.Fatalf("decode twice: %v, want ErrFrameHeaderDuplicate", err)
	}
}

// A name near it is not it: neither produced nor consumed, so no producer can
// frame a rule under a spelling a requester's gateway would read as the mark.
func TestFrameRefusal_ANearMissIsNotCarried(t *testing.T) {
	for _, name := range []string{
		"X-SHN-Refusal", "refusals", "refused", "refusal ", " refusal", "refusalRule", "rule", "mark", "X-Refusal",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeHTTPFrameHeaders(403, map[string]string{name: "authority"}, nil); err == nil {
				t.Fatal("encoded")
			}
			hdr, _, err := DecodeHTTPFrame(mustEncodeRawFrame(t, `{"status":403,"headers":{"`+name+`":"authority"}}`, nil))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(hdr.Headers) != 0 {
				t.Fatalf("decoded %q", hdr.Headers)
			}
		})
	}
}

// A decoder before this one (shn-sdk v1.19.0, which shn-gateway v1.18.0 pins,
// and shn-sdk v1.20.0, which shn-gateway v1.19.0 pins) drops refusal without
// error and reads the rest of the frame as before, so an older requester's
// gateway carries the refusal as it always has.
func TestFrameRefusal_OlderDecoderDropsIt(t *testing.T) {
	body := []byte(`{"error":"the payer's gateway refused it"}`)
	frame, err := EncodeHTTPFrameHeaders(403, map[string]string{
		"Content-Type":        "application/json",
		FrameHeaderRetryAfter: "5",
		FrameHeaderRefusal:    "consent",
	}, body)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	for name, names := range map[string]map[string]string{"v1.19.0": v1190FrameHeaderNames, "v1.20.0": v1200FrameHeaderNames} {
		hdr, got, err := decodeHTTPFrame(frame, names)
		if err != nil || !bytes.Equal(got, body) || hdr.Status != 403 {
			t.Fatalf("%s decode: %v %d %q", name, err, hdr.Status, got)
		}
		want := map[string]string{"Content-Type": "application/json", FrameHeaderRetryAfter: "5"}
		if len(hdr.Headers) != len(want) {
			t.Fatalf("%s decode kept %q, want %q", name, hdr.Headers, want)
		}
		for k, v := range want {
			if hdr.Headers[k] != v {
				t.Fatalf("%s decode: %s = %q, want %q", name, k, hdr.Headers[k], v)
			}
		}
	}
}

// ParseFrameRefusal reads exactly one of the closed rules, in its one
// spelling, by structure alone; every other value, other and the marks that
// name no rule among them, names none.
func TestParseFrameRefusal(t *testing.T) {
	want := []string{"authentication", "authority", "consent", "routing", "replay", "integrity", "audit", "fidelity", "conformance", "limit"}
	if !slices.Equal(FrameRefusalRules(), want) {
		t.Fatalf("FrameRefusalRules() = %q, want %q", FrameRefusalRules(), want)
	}
	rules := FrameRefusalRules()
	rules[0] = "mutated"
	if FrameRefusalRules()[0] != "authentication" {
		t.Fatal("FrameRefusalRules returned the package's own slice")
	}
	for _, v := range want {
		if got, ok := ParseFrameRefusal(v); !ok || got != v {
			t.Fatalf("ParseFrameRefusal(%q) = %q, %v", v, got, ok)
		}
	}
	for _, v := range []string{
		"", "other", "fault", "participant-system", "unreachable", "Authority", "AUTHORITY", " authority", "authority ",
		"authority,consent", "authority consent", "authority;stage=build", "fidelity;stage=build", "authn", "rule", strings.Repeat("a", 64),
	} {
		if got, ok := ParseFrameRefusal(v); ok || got != "" {
			t.Fatalf("ParseFrameRefusal(%q) = %q, %v; want no rule", v, got, ok)
		}
	}
}
