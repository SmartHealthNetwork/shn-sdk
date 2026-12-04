package shnsdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"
)

func newAnswerLimitRig(t *testing.T) (*paFakeSubstrate, Identity, Endpoints, Payer) {
	t.Helper()
	_, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), paRequired: true,
	}
	id, ep, payer, _ := newPATestRig(t, f)
	return f, id, ep, payer
}

// tooLargeLimit returns the limit of the answer-too-large error err carries,
// failing the test when err is not one.
func tooLargeLimit(t *testing.T, err error) int64 {
	t.Helper()
	var tooLarge *http.MaxBytesError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("error %v, want an answer over its limit (*http.MaxBytesError)", err)
	}
	if !strings.Contains(err.Error(), "response body too large") {
		t.Errorf("error %q does not say the answer is too large", err)
	}
	return tooLarge.Limit
}

// Every leg the prior-auth sender routes states the answer envelope it reads:
// the leg's own limit, which is 22 MiB on the questionnaire fetch and 8 MiB
// on the others.
func TestRunPriorAuth_StatesItsAnswerLimitOnEveryLeg(t *testing.T) {
	f, id, ep, payer := newAnswerLimitRig(t)
	if _, err := id.RunPriorAuth(context.Background(), http.DefaultClient, ep, payer, demoPARequest()); err != nil {
		t.Fatalf("RunPriorAuth: %v", err)
	}
	legs := []string{"crd-order-select", "dtr-questionnaire-fetch", "pas-claim"}
	for _, leg := range legs {
		got, ok := f.capturedAnswerMax[leg]
		if !ok {
			t.Errorf("%s: the leg was not routed", leg)
			continue
		}
		if want := strconv.Itoa(MaxResponseBytesFor(leg)); got != want {
			t.Errorf("%s: stated answer limit %q, want %q", leg, got, want)
		}
	}
	if got := f.capturedAnswerMax["dtr-questionnaire-fetch"]; got != strconv.Itoa(22<<20) {
		t.Errorf("questionnaire fetch: stated %q, want 22 MiB", got)
	}
}

// A questionnaire answer above the network's 8 MiB, up to the leg's 16 MiB
// body, is carried whole; one byte over 16 MiB, though its envelope is under
// the leg's 22 MiB, is refused as too large, never returned.
func TestRunLeg_QuestionnaireAnswerToTheLegsLimit(t *testing.T) {
	for _, row := range []struct {
		name   string
		status int
		size   int
		ok     bool
	}{
		{"12 MiB, above the network's 8", http.StatusOK, 12 << 20, true},
		{"at the leg's 16 MiB body limit", http.StatusOK, MaxQuestionnaireAnswerBytes, true},
		{"one byte over the leg's body limit", http.StatusOK, MaxQuestionnaireAnswerBytes + 1, false},
		{"an application answer one byte over the leg's body limit", http.StatusUnprocessableEntity, MaxQuestionnaireAnswerBytes + 1, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			f, id, ep, payer := newAnswerLimitRig(t)
			f.frameLeg, f.frameStatus = "dtr-questionnaire-fetch", row.status
			f.frameBody = bytes.Repeat([]byte("q"), row.size)
			got, err := id.runLeg(context.Background(), http.DefaultClient, ep, payer, "pci-1",
				"dtr-questionnaire-fetch", "dtr-questionnaire-fetch", "dtr-questionnaire", []byte(`{}`))
			if row.ok {
				if err != nil {
					t.Fatalf("runLeg: %v", err)
				}
				if !bytes.Equal(got, f.frameBody) {
					t.Fatalf("answer of %d bytes, want the %d sent, whole", len(got), row.size)
				}
				return
			}
			if got != nil {
				t.Fatalf("an answer of %d bytes returned, want none", len(got))
			}
			if lim := tooLargeLimit(t, err); lim != MaxQuestionnaireAnswerBytes {
				t.Errorf("limit %d, want the leg's body limit %d", lim, MaxQuestionnaireAnswerBytes)
			}
		})
	}
}

// An answer envelope over the leg's limit fails as too large at the read,
// never cut at the limit and then misread as a broken envelope.
func TestRunLeg_AnswerEnvelopeOverTheLegsLimit(t *testing.T) {
	for _, leg := range []struct{ name, op, respOp string }{
		{"crd-order-select", "crd-order-select", "crd-cards"},
		{"dtr-questionnaire-fetch", "dtr-questionnaire-fetch", "dtr-questionnaire"},
	} {
		t.Run(leg.name, func(t *testing.T) {
			f, id, ep, payer := newAnswerLimitRig(t)
			f.oversizeLeg = leg.name
			got, err := id.runLeg(context.Background(), http.DefaultClient, ep, payer, "pci-1",
				leg.name, leg.op, leg.respOp, []byte(`{}`))
			if got != nil {
				t.Fatalf("an answer of %d bytes returned, want none", len(got))
			}
			if lim := tooLargeLimit(t, err); lim != int64(MaxResponseBytesFor(leg.name)) {
				t.Errorf("limit %d, want the leg's envelope limit %d", lim, MaxResponseBytesFor(leg.name))
			}
			if strings.Contains(err.Error(), "decode") {
				t.Errorf("error %q reads as a broken envelope", err)
			}
		})
	}
}

// The eligibility sender states the 8 MiB it reads, and an answer over that
// fails as too large, not as a broken envelope.
func TestRunEligibility_StatesItsAnswerLimitAndRefusesOver(t *testing.T) {
	signPub, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	id, _ := GenerateIdentity("ext-provider")
	id.Clock = func() time.Time { return now }
	f := &fakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", covered: true, now: now, requesterEnc: id.EncPub,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", f.authorizeHandler)
	authzSrv := httptest.NewServer(mux)
	defer authzSrv.Close()
	var stated string
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stated = r.Header.Get(AnswerMaxBytesHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(bytes.Repeat([]byte("a"), MaxResponseBytes+1))
	}))
	defer hubSrv.Close()

	_, _, err := id.RunEligibility(context.Background(), authzSrv.Client(),
		Endpoints{HubURL: hubSrv.URL, AuthzURL: authzSrv.URL},
		Payer{ID: "payer", Identity: CMSPayerIdentity, EncPub: payerPub, AuthzPub: signPub},
		"9999999999", "MBR-COVERED", "1975-04-02", "Johansson")
	if stated != strconv.Itoa(MaxResponseBytes) {
		t.Errorf("stated answer limit %q, want %d", stated, MaxResponseBytes)
	}
	if lim := tooLargeLimit(t, err); lim != MaxResponseBytes {
		t.Errorf("limit %d, want %d", lim, MaxResponseBytes)
	}
}

// PostRaw reads an answer up to MaxResponseBytes whole, and fails one over it
// as too large, whatever its status, rather than cutting it.
func TestPostRaw_AnswerToTheLimit(t *testing.T) {
	for _, row := range []struct {
		name   string
		status int
		size   int
		ok     bool
	}{
		{"2xx at the limit", http.StatusOK, MaxResponseBytes, true},
		{"2xx over the limit", http.StatusOK, MaxResponseBytes + 1, false},
		{"4xx over the limit", http.StatusBadRequest, MaxResponseBytes + 1, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(row.status)
				_, _ = w.Write(bytes.Repeat([]byte("a"), row.size))
			}))
			defer srv.Close()
			err := PostRaw(context.Background(), srv.Client(), srv.URL, []byte(`{}`), nil, nil)
			if row.ok {
				if err != nil {
					t.Fatalf("PostRaw: %v", err)
				}
				return
			}
			if lim := tooLargeLimit(t, err); lim != MaxResponseBytes {
				t.Errorf("limit %d, want %d", lim, MaxResponseBytes)
			}
		})
	}
}
