package shnsdk

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// v1190FrameHeaderNames is the allowlist shn-sdk v1.19.0 decodes: everything
// before Accept, format and edited.
var v1190FrameHeaderNames = foldedFrameHeaderNames("Content-Type", FrameHeaderContractVersion, FrameHeaderOperation,
	FrameHeaderETag, FrameHeaderLastModified, FrameHeaderRetryAfter,
	FrameHeaderOperationSubpath, FrameHeaderOperationBase, FrameHeaderOperationAddressTags,
	FrameHeaderReadPath, FrameHeaderTaskLocation, FrameHeaderCDSService,
	FrameHeaderSubscriptionEndpoint, FrameHeaderSubscriptionChannel, FrameHeaderStatedBase, FrameHeaderSubscriptionRequest,
	FrameHeaderSubscriptionLocation, FrameHeaderIfMatch, FrameHeaderPrefer)

// v1hdrHeaders are the headers RequestFrameV1Hdr declares a holder reads, each
// with its one wire spelling, other spellings a producer may give it in, and
// values it carries as sent.
var v1hdrHeaders = []struct {
	name      string
	spellings []string
	values    []string
}{
	{FrameHeaderAccept, []string{"accept", "ACCEPT", "aCCept"}, []string{
		"application/fhir+json", "application/json", "application/fhir+json; fhirVersion=4.0",
		"application/fhir+json;q=0.9, application/json;q=0.8", "*/*", "text/html", "nonsense"}},
	{FrameHeaderFormat, []string{"Format", "FORMAT"}, []string{"json", "application/fhir+json", "xml", "application/fhir+json;fhirVersion=4.0", "anything"}},
	{FrameHeaderEdited, []string{"Edited", "EDITED"}, []string{"E-24", "E-10,E-24", "E-01,E-16,E-24"}},
}

// Accept, format and edited cross the seal as sent, under their one wire
// spelling whatever spelling they were given in: a frame carries the value,
// it does not judge it.
func TestV1HdrHeaders_RoundTripAsSent(t *testing.T) {
	for _, h := range v1hdrHeaders {
		for _, v := range h.values {
			for _, name := range append([]string{h.name}, h.spellings...) {
				frame, err := EncodeHTTPFrameHeaders(200, map[string]string{"Content-Type": "application/fhir+json", name: v}, []byte(`{}`))
				if err != nil {
					t.Fatalf("encode %s %q: %v", name, v, err)
				}
				if !bytes.Contains(frame, []byte(`"`+h.name+`":`)) {
					t.Fatalf("encode %s: the header segment %q does not spell it %s", name, frame, h.name)
				}
				hdr, _, err := DecodeHTTPFrame(frame)
				if err != nil || hdr.Headers[h.name] != v || len(hdr.Headers) != 2 {
					t.Fatalf("decode %s %q: %v %q", name, v, err, hdr.Headers)
				}
			}
		}
	}
}

// Each is carried on a request frame and on an answer frame alike: the codec
// reads no direction, which is the producer's rule.
func TestV1HdrHeaders_AllTogether(t *testing.T) {
	in := map[string]string{
		"Content-Type":    "application/json",
		FrameHeaderPrefer: "respond-async, return=representation, wait=10",
		FrameHeaderAccept: "application/json",
		FrameHeaderFormat: "json",
		FrameHeaderEdited: "E-24",
	}
	frame, err := EncodeHTTPFrameHeaders(200, in, []byte(`{}`))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	hdr, _, err := DecodeHTTPFrame(frame)
	if err != nil || len(hdr.Headers) != len(in) {
		t.Fatalf("decode: %v %q", err, hdr.Headers)
	}
	for k, v := range in {
		if hdr.Headers[k] != v {
			t.Fatalf("%s = %q, want %q", k, hdr.Headers[k], v)
		}
	}
}

// A value the frame's JSON would change is refused where it is made, so the
// recipient never sends its system a field other than the one sent, and a
// requester never reads an edit list other than the one framed.
func TestV1HdrHeaders_RefusesAValueTheFrameWouldChange(t *testing.T) {
	for _, h := range v1hdrHeaders {
		for _, v := range []string{"x\r\nX-Injected: 1", "x\x00", "x\x7f", "x\xff"} {
			if _, err := EncodeHTTPFrameHeaders(200, map[string]string{h.name: v}, nil); !errors.Is(err, ErrFrameHeaderValue) {
				t.Fatalf("%s %q: %v, want ErrFrameHeaderValue", h.name, v, err)
			}
		}
	}
}

// Each given twice, under two spellings, is refused where it is made, and a
// frame that carries one twice with different values is not read.
func TestV1HdrHeaders_GivenTwice(t *testing.T) {
	for _, h := range v1hdrHeaders {
		if _, err := EncodeHTTPFrameHeaders(200, map[string]string{h.name: h.values[0], strings.ToUpper(h.name): h.values[1]}, nil); !errors.Is(err, ErrFrameHeaderDuplicate) {
			t.Fatalf("encode %s twice: %v, want ErrFrameHeaderDuplicate", h.name, err)
		}
		frame := mustEncodeRawFrame(t, `{"status":200,"headers":{"`+h.name+`":"`+h.values[0]+`","`+strings.ToUpper(h.name)+`":"`+h.values[1]+`"}}`, nil)
		if _, _, err := DecodeHTTPFrame(frame); !errors.Is(err, ErrFrameHeaderDuplicate) {
			t.Fatalf("decode %s twice: %v, want ErrFrameHeaderDuplicate", h.name, err)
		}
	}
}

// A name near one of them is not it: each is neither produced nor consumed,
// so a producer cannot frame a field under a near spelling that a recipient
// would read as another.
func TestV1HdrHeaders_ANearMissIsNotCarried(t *testing.T) {
	for _, name := range []string{
		"_format", "_Format", "formats", "format ", " format", "fmt", "X-Format",
		"Accept-Encoding", "Accept-Language", "Accept-Charset", "Accepts", "Accept ",
		"X-SHN-Edited", "edits", "Edited-By", "edited ", "editedIds", "answerEdits",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeHTTPFrameHeaders(200, map[string]string{name: "x"}, nil); err == nil {
				t.Fatal("encoded")
			}
			hdr, _, err := DecodeHTTPFrame(mustEncodeRawFrame(t, `{"status":200,"headers":{"`+name+`":"x"}}`, nil))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(hdr.Headers) != 0 {
				t.Fatalf("decoded %q", hdr.Headers)
			}
		})
	}
}

// A decoder before shn-sdk v1.20.0 drops Accept, format and edited without
// error and reads the rest of the frame as before, so its gateway sends its
// system no Accept or _format of the requester's, and reads no edit signal,
// as every gateway did before.
func TestV1HdrHeaders_OlderDecoderDropsThem(t *testing.T) {
	body := []byte(`{"resourceType":"Bundle"}`)
	frame, err := EncodeHTTPFrameHeaders(200, map[string]string{
		"Content-Type":    "application/fhir+json",
		FrameHeaderETag:   `"v7"`,
		FrameHeaderAccept: "application/json",
		FrameHeaderFormat: "json",
		FrameHeaderEdited: "E-24",
	}, body)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	hdr, got, err := decodeHTTPFrame(frame, v1190FrameHeaderNames)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("older decode: %v %q", err, got)
	}
	want := map[string]string{"Content-Type": "application/fhir+json", FrameHeaderETag: `"v7"`}
	if len(hdr.Headers) != len(want) {
		t.Fatalf("older decode kept %q, want %q", hdr.Headers, want)
	}
	for k, v := range want {
		if hdr.Headers[k] != v {
			t.Fatalf("older decode: %s = %q, want %q", k, hdr.Headers[k], v)
		}
	}
}

// ParseFrameEdited reads an edited value as its ids, in order, by structure
// alone, in the network's edit-id shape (the Audit Plane's module.edits):
// "E-" then two digits or one to sixteen lower-case letters, at most sixteen
// ids. Every departure from the list's shape is refused as ErrFrameEdited. An
// id no registry holds still parses: registry membership is the reading
// gateway's to decide.
func TestParseFrameEdited(t *testing.T) {
	sixteen := make([]string, 0, 17)
	for n := 10; n < 26; n++ {
		sixteen = append(sixteen, "E-"+strconv.Itoa(n))
	}
	for v, want := range map[string][]string{
		"E-24":                     {"E-24"},
		"E-10,E-24":                {"E-10", "E-24"},
		"E-24,E-10":                {"E-24", "E-10"},
		"E-01,E-16,E-24":           {"E-01", "E-16", "E-24"},
		"E-00":                     {"E-00"},
		"E-99":                     {"E-99"},
		"E-a":                      {"E-a"},
		"E-xlate":                  {"E-xlate"},
		"E-abcdefghijklmnop":       {"E-abcdefghijklmnop"},
		"E-10,E-xlate":             {"E-10", "E-xlate"},
		strings.Join(sixteen, ","): sixteen,
	} {
		if got, err := ParseFrameEdited(v); err != nil || !slices.Equal(got, want) {
			t.Fatalf("ParseFrameEdited(%q) = %q, %v; want %q", v, got, err, want)
		}
	}
	for _, v := range []string{
		"", ",", "E-24,", ",E-24", "E-10,,E-24",
		"E-24, E-10", " E-24", "E-24 ", "E-10 ,E-24", "E-10;E-24", "E-10 E-24",
		"E-24,E-24", "E-10,E-24,E-10", "E-xlate,E-xlate",
		"E-2", "E-", "E-100", "E-024", "E-0024", "E24", "e-24", "E_24", "E-2a", "E-a2", "E-+24", "E--24",
		"E-24a", "EE-24", "X-24", "E-A", "E-Xlate", "E-x-late", "E-x_late", "E-abcdefghijklmnopq",
		"E-\u0662\u0664", "E-\uff12\uff14", "E-\u00e9",
		"answer-location-remove", "E-24; signed=\"a\"", "E-24\t",
		strings.Join(append(slices.Clone(sixteen), "E-26"), ","),
	} {
		if got, err := ParseFrameEdited(v); !errors.Is(err, ErrFrameEdited) {
			t.Fatalf("ParseFrameEdited(%q) = %q, %v; want ErrFrameEdited", v, got, err)
		}
	}
}

// Only the exact v1hdr token declares the capability, and the token is one the
// registry accepts.
func TestSupportsRequestFrameV1Hdr(t *testing.T) {
	for _, row := range []struct {
		frames []string
		want   bool
	}{
		{[]string{RequestFrameV1, RequestFrameV1Op, RequestFrameV1Hdr}, true},
		{[]string{RequestFrameV1Hdr}, true},
		{[]string{RequestFrameV1, RequestFrameV1Op, RequestFrameV1OpSub, RequestFrameCDexLoc, RequestFrameV1CDS}, false},
		{[]string{"V1HDR", "v1hdr ", "v1hdrs", "v1-hdr", "v1hd", "hdr"}, false},
		{nil, false},
	} {
		if got := SupportsRequestFrameV1Hdr(row.frames); got != row.want {
			t.Fatalf("SupportsRequestFrameV1Hdr(%q) = %v, want %v", row.frames, got, row.want)
		}
	}
	if !regexp.MustCompile(`^[a-z0-9]{1,16}$`).MatchString(RequestFrameV1Hdr) {
		t.Fatalf("%q is not a token the registry accepts", RequestFrameV1Hdr)
	}
}

// SupportedRequestFrames does not list v1hdr: reading those headers is the
// holder's gateway's own capability, so a registration built with this
// library does not declare it unless the holder adds it.
func TestSupportedRequestFrames_DoesNotDeclareV1Hdr(t *testing.T) {
	if got := SupportedRequestFrames(); slices.Contains(got, RequestFrameV1Hdr) || SupportsRequestFrameV1Hdr(got) {
		t.Fatalf("SupportedRequestFrames() = %q declares %s", got, RequestFrameV1Hdr)
	}
}
