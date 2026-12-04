package shnsdk

import (
	"slices"
	"strings"
	"testing"
)

func TestTransactionTypeNames(t *testing.T) {
	all := PrefixedTransactionTypes()
	if len(all) != 20 {
		t.Fatalf("%d legs, want 20", len(all))
	}
	for flat, prefixed := range all {
		ws, name, ok := strings.Cut(prefixed, ".")
		if !ok || name != flat || (ws != "pa" && ws != "fqs") {
			t.Errorf("%s: prefixed name %q is not a workstream prefix plus the flat name", flat, prefixed)
		}
		for _, n := range []string{flat, prefixed} {
			if p, ok := PrefixedTransactionType(n); !ok || p != prefixed {
				t.Errorf("PrefixedTransactionType(%q) = %q, %v; want %q", n, p, ok, prefixed)
			}
			if f, ok := FlatTransactionType(n); !ok || f != flat {
				t.Errorf("FlatTransactionType(%q) = %q, %v; want %q", n, f, ok, flat)
			}
		}
	}
	if all["federated-query"] != "fqs.federated-query" {
		t.Errorf("federated-query takes the fqs prefix, got %q", all["federated-query"])
	}
	for _, n := range []string{"", "patient-access-read", "pa.patient-access-read", "pa.federated-query", "fqs.pas-claim", "pa."} {
		if _, ok := PrefixedTransactionType(n); ok {
			t.Errorf("PrefixedTransactionType(%q) accepted a name that is no leg's", n)
		}
		if _, ok := FlatTransactionType(n); ok {
			t.Errorf("FlatTransactionType(%q) accepted a name that is no leg's", n)
		}
	}
	all["pas-claim"] = "x"
	if p, _ := PrefixedTransactionType("pas-claim"); p != "pa.pas-claim" {
		t.Error("PrefixedTransactionTypes returned the table itself, not a copy")
	}
}

func TestWireProtocolVersionsNamesTheVersionSpoken(t *testing.T) {
	if !slices.Contains(WireProtocolVersions(), WireProtocolVersion) {
		t.Fatalf("WireProtocolVersions() = %v lacks WireProtocolVersion %q", WireProtocolVersions(), WireProtocolVersion)
	}
}

// TestTransactionTypeAnswerEnvelope: every leg in the table has an answer
// envelope, read by either of its names; a name no leg has has none. The
// platform's parity suite holds each value to the taxonomy's row.
func TestTransactionTypeAnswerEnvelope(t *testing.T) {
	for flat, prefixed := range PrefixedTransactionTypes() {
		a, okA := TransactionTypeAnswerEnvelope(flat)
		b, okB := TransactionTypeAnswerEnvelope(prefixed)
		if !okA || !okB || a != b || (a != AnswerEnvelopeFHIR && a != AnswerEnvelopeJSON) {
			t.Errorf("%s / %s: answer envelope %q,%v / %q,%v, want one closed value by either name", flat, prefixed, a, okA, b, okB)
		}
	}
	for flat, want := range map[string]string{"pas-claim": AnswerEnvelopeFHIR, "crd-order-select": AnswerEnvelopeJSON, "patient-dtr": AnswerEnvelopeJSON, "federated-query": AnswerEnvelopeFHIR} {
		if got, _ := TransactionTypeAnswerEnvelope(flat); got != want {
			t.Errorf("%s: answer envelope %q, want %q", flat, got, want)
		}
	}
	for _, name := range []string{"", "pa.", "toy-echo", "PAS-CLAIM", "pa.pas-claim.x"} {
		if got, ok := TransactionTypeAnswerEnvelope(name); ok || got != "" {
			t.Errorf("%q: answer envelope %q, %v, want none", name, got, ok)
		}
	}
}

// A CDex Task subscription's two legs are in the table, each a pa leg marked
// with the release that carries its taxonomy row, 1.13.0, with a FHIR answer
// envelope, by either name.
func TestTransactionTypes_SubscriptionLegs(t *testing.T) {
	for _, flat := range []string{"cdex-task-subscribe", "cdex-task-signal"} {
		prefixed := "pa." + flat
		if p, ok := PrefixedTransactionType(flat); !ok || p != prefixed {
			t.Errorf("%s: prefixed %q %v, want %q", flat, p, ok, prefixed)
		}
		for _, name := range []string{flat, prefixed} {
			if since, ok := TransactionTypeSince(name); !ok || since != "1.13.0" {
				t.Errorf("%s: since %q %v, want 1.13.0", name, since, ok)
			}
			if env, ok := TransactionTypeAnswerEnvelope(name); !ok || env != AnswerEnvelopeFHIR {
				t.Errorf("%s: answer envelope %q %v, want %q", name, env, ok, AnswerEnvelopeFHIR)
			}
		}
	}
}

// The table's later legs, each a pa leg marked with the shn-gateway release
// that carries its taxonomy row, with a FHIR answer envelope, by either name:
// a PAS topic Subscription's three legs, from 1.16.0, and a DTR client's
// ValueSet $expand and $log-questionnaire-errors legs, ahead of their rows,
// marked with the release that will carry them, 1.19.0.
func TestTransactionTypes_PASSubscriptionAndDTROperationLegs(t *testing.T) {
	for flat, want := range map[string]string{
		"pas-subscription-subscribe":  "1.16.0",
		"pas-subscription-notify":     "1.16.0",
		"pas-subscription-signal":     "1.16.0",
		"dtr-valueset-expand":         "1.19.0",
		"dtr-questionnaire-error-log": "1.19.0",
	} {
		prefixed := "pa." + flat
		if p, ok := PrefixedTransactionType(flat); !ok || p != prefixed {
			t.Errorf("%s: prefixed %q %v, want %q", flat, p, ok, prefixed)
		}
		if f, ok := FlatTransactionType(prefixed); !ok || f != flat {
			t.Errorf("%s: flat %q %v, want %q", prefixed, f, ok, flat)
		}
		for _, name := range []string{flat, prefixed} {
			if since, ok := TransactionTypeSince(name); !ok || since != want {
				t.Errorf("%s: since %q %v, want %s", name, since, ok, want)
			}
			if env, ok := TransactionTypeAnswerEnvelope(name); !ok || env != AnswerEnvelopeFHIR {
				t.Errorf("%s: answer envelope %q %v, want %q", name, env, ok, AnswerEnvelopeFHIR)
			}
		}
	}
}

// A CRD client's appointment-book, encounter-start and encounter-discharge
// calls share one leg, crd-visit, in the table ahead of its taxonomy row: a
// pa leg marked with the shn-gateway release that will carry its row, 1.20.0,
// with the CDS Hooks legs' JSON answer envelope and the network's answer
// limit, by either name.
func TestTransactionTypes_CRDVisitLeg(t *testing.T) {
	const flat, prefixed = "crd-visit", "pa.crd-visit"
	if p, ok := PrefixedTransactionType(flat); !ok || p != prefixed {
		t.Errorf("%s: prefixed %q %v, want %q", flat, p, ok, prefixed)
	}
	if f, ok := FlatTransactionType(prefixed); !ok || f != flat {
		t.Errorf("%s: flat %q %v, want %q", prefixed, f, ok, flat)
	}
	for _, name := range []string{flat, prefixed} {
		if since, ok := TransactionTypeSince(name); !ok || since != "1.20.0" {
			t.Errorf("%s: since %q %v, want 1.20.0", name, since, ok)
		}
		if env, ok := TransactionTypeAnswerEnvelope(name); !ok || env != AnswerEnvelopeJSON {
			t.Errorf("%s: answer envelope %q %v, want %q", name, env, ok, AnswerEnvelopeJSON)
		}
		if got := MaxResponseBytesFor(name); got != MaxResponseBytes {
			t.Errorf("%s: answer limit %d, want %d", name, got, MaxResponseBytes)
		}
		if got := MaxRequestBytesFor(name); got != MaxRequestBytes {
			t.Errorf("%s: request limit %d, want %d", name, got, MaxRequestBytes)
		}
	}
}
