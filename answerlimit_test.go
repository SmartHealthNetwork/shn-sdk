package shnsdk

import (
	"encoding/base64"
	"strconv"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

// Every leg of the taxonomy has an answer limit: the global MaxResponseBytes
// for the envelope and its body, but for the legs with their own
// (responseCaps), in either form of the leg's name. A name no leg has gets
// the global limit, never a larger one.
func TestMaxResponseBytesFor(t *testing.T) {
	legs := PrefixedTransactionTypes()
	if len(legs) == 0 {
		t.Fatal("no legs in the taxonomy table")
	}
	for flat, prefixed := range legs {
		wantEnv, wantBody := MaxResponseBytes, MaxResponseBytes
		if flat == "dtr-questionnaire-fetch" || flat == "dtr-valueset-expand" {
			wantEnv, wantBody = MaxQuestionnaireAnswerEnvelopeBytes, MaxQuestionnaireAnswerBytes
		}
		for _, name := range []string{flat, prefixed} {
			if got := MaxResponseBytesFor(name); got != wantEnv {
				t.Errorf("%s: answer envelope limit %d, want %d", name, got, wantEnv)
			}
			if got := MaxResponseBodyBytesFor(name); got != wantBody {
				t.Errorf("%s: answer body limit %d, want %d", name, got, wantBody)
			}
		}
	}
	for leg := range responseCaps {
		if _, ok := FlatTransactionType(leg); !ok {
			t.Errorf("responseCaps names %q, which is no leg of the taxonomy", leg)
		}
	}
	for _, name := range []string{"", "no-such-leg", "pa.no-such-leg", "fqs.dtr-questionnaire-fetch", "DTR-QUESTIONNAIRE-FETCH"} {
		if got := MaxResponseBytesFor(name); got != MaxResponseBytes {
			t.Errorf("%q: answer envelope limit %d, want the global %d", name, got, MaxResponseBytes)
		}
		if got := MaxResponseBodyBytesFor(name); got != MaxResponseBytes {
			t.Errorf("%q: answer body limit %d, want the global %d", name, got, MaxResponseBytes)
		}
	}
}

// The questionnaire answer's envelope limit carries a body at its body limit:
// the body, its answer frame and the seal, base64 in the envelope, plus the
// envelope's metadata. And it is no larger than that needs. The body limit is
// the strict scan's bound, the same as the attachment ceiling.
func TestMaxQuestionnaireAnswerEnvelopeCarriesTheBody(t *testing.T) {
	const frameAndSeal = 6 + maxFrameHeaderBytes + box.AnonymousOverhead
	const metadata = 128 << 10
	sealed := base64.StdEncoding.EncodedLen(MaxQuestionnaireAnswerBytes + frameAndSeal)
	if MaxQuestionnaireAnswerEnvelopeBytes < sealed+metadata {
		t.Fatalf("envelope limit %d, under the %d a body at the limit seals to with its metadata", MaxQuestionnaireAnswerEnvelopeBytes, sealed+metadata)
	}
	if MaxQuestionnaireAnswerEnvelopeBytes > sealed+(1<<20) {
		t.Fatalf("envelope limit %d, more than 1 MiB over the %d a body at the limit needs", MaxQuestionnaireAnswerEnvelopeBytes, sealed)
	}
	if MaxQuestionnaireAnswerBytes != MaxAttachmentBytes {
		t.Fatalf("answer body limit %d, want the strict scan's bound %d", MaxQuestionnaireAnswerBytes, MaxAttachmentBytes)
	}
}

// EffectiveAnswerLimit's whole table: the stated limit is taken as stated
// between the network's 8 MiB and the leg's own limit; below 8 MiB, absent or
// unreadable it is 8 MiB, since every leg carries 8 MiB and no requester can
// ask for less; above the leg's limit it is the leg's limit.
func TestEffectiveAnswerLimit(t *testing.T) {
	const dtr = "dtr-questionnaire-fetch"
	mib := func(n int) string { return strconv.Itoa(n << 20) }
	rows := []struct {
		name, leg, stated string
		want              int
	}{
		{"absent", dtr, "", MaxResponseBytes},
		{"unreadable: not a number", dtr, "lots", MaxResponseBytes},
		{"unreadable: signed", dtr, "+" + mib(12), MaxResponseBytes},
		{"unreadable: negative", dtr, "-1", MaxResponseBytes},
		{"unreadable: spaced", dtr, mib(12) + " ", MaxResponseBytes},
		{"unreadable: hex", dtr, "0x1000000", MaxResponseBytes},
		{"unreadable: decimal point", dtr, "12582912.0", MaxResponseBytes},
		{"18 digits: clamped", dtr, "999999999999999999", MaxQuestionnaireAnswerEnvelopeBytes},
		{"19 digits: clamped", dtr, "1000000000000000000", MaxQuestionnaireAnswerEnvelopeBytes},
		{"past int64: clamped", dtr, "99999999999999999999999", MaxQuestionnaireAnswerEnvelopeBytes},
		{"leading zeros", dtr, "0000000000000000000000" + mib(12), 12 << 20},
		{"all zeros, long", dtr, "0000000000000000000000000", MaxResponseBytes},
		{"below the floor: zero", dtr, "0", MaxResponseBytes},
		{"below the floor: 1 MiB", dtr, mib(1), MaxResponseBytes},
		{"below the floor: one byte under", dtr, strconv.Itoa(MaxResponseBytes - 1), MaxResponseBytes},
		{"at the floor", dtr, mib(8), MaxResponseBytes},
		{"between the floor and the leg's limit", dtr, mib(12), 12 << 20},
		{"at the leg's limit", dtr, mib(22), MaxQuestionnaireAnswerEnvelopeBytes},
		{"above the leg's limit: clamped", dtr, strconv.Itoa(MaxQuestionnaireAnswerEnvelopeBytes + 1), MaxQuestionnaireAnswerEnvelopeBytes},
		{"far above the leg's limit: clamped", dtr, mib(1024), MaxQuestionnaireAnswerEnvelopeBytes},
		{"the prefixed name", "pa." + dtr, mib(12), 12 << 20},
		{"a leg with no limit of its own", "crd-order-select", mib(22), MaxResponseBytes},
		{"a leg with no limit of its own, absent", "pas-claim", "", MaxResponseBytes},
		{"a name no leg has", "no-such-leg", mib(22), MaxResponseBytes},
	}
	for _, r := range rows {
		if got := EffectiveAnswerLimit(r.leg, r.stated); got != r.want {
			t.Errorf("%s: EffectiveAnswerLimit(%q, %q) = %d, want %d", r.name, r.leg, r.stated, got, r.want)
		}
	}
	if AnswerMaxBytesHeader != "X-SHN-Answer-Max-Bytes" {
		t.Errorf("header %q, want X-SHN-Answer-Max-Bytes", AnswerMaxBytesHeader)
	}
}
