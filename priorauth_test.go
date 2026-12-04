package shnsdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"
)

// paFakeSubstrate is a stand-in for the Authorization Framework + Hub + payer for
// the three PA legs (CRD order-select, DTR questionnaire-fetch, PAS submit), just
// enough to exercise RunPriorAuth hermetically (no internal/). It mints tokens with
// a test signing key and answers each leg in-process. The cross-module conformance
// test drives the SDK against the REAL substrate; this only proves the SDK's own
// orchestrator wiring without a network.
//
// The per-leg request→response op/frame pinning mirrors the substrate's
// hubsvc.requestOp/responseOp maps so VerifyBound (per leg) exercises the same
// bindings.
type paFakeSubstrate struct {
	signPriv     ed25519.PrivateKey
	payerEnc     *[32]byte
	payerPub     *[32]byte
	payerID      string
	now          time.Time
	requesterEnc *[32]byte

	// paRequired controls the CRD cards verdict. false → no-pa-required short-circuit.
	paRequired bool
	// malformCards makes the CRD leg return non-JSON, to drive a leg-attributed error.
	malformCards bool
	// frameLeg, if non-empty, seals a v1 HTTP frame carrying frameStatus/frameBody
	// as the response payload for the leg whose TransactionType equals frameLeg,
	// instead of payloadFor's normal answer — drives the framed-app-error
	// behavioral test on a mid-orchestration leg (e.g. PAS).
	frameLeg    string
	frameStatus int
	frameBody   []byte

	// capturedRequestFramed/capturedRequestClaim record, per REQUEST
	// TransactionType, whether the payload the originator sealed arrived as a v1
	// frame and (if so) its contractVersion claim — the REQUEST-framing
	// assertions (request-frame contract, published-SDK parity — v0.38.0).
	// Populated unconditionally by routeHandler; nil until the first leg routes.
	capturedRequestFramed map[string]bool
	capturedRequestClaim  map[string]string

	// doStamp/stampLeg/stampToken seal a SUCCESS response for the leg whose
	// TransactionType equals stampLeg as a v1 frame carrying stampToken as its
	// contractVersion header ("" ⇒ the header is omitted entirely — the "framed
	// but unstamped" tolerated case) instead of payloadFor's plain seal — the contractVersion
	// stamp-verify assertions (unframeAnswer's expectedToken check).
	doStamp    bool
	stampLeg   string
	stampToken string

	// capturedDTRFetch records the opened (unframed) request plaintext of the
	// dtr-questionnaire-fetch leg — the responder/fetch adoption test below reads
	// it to assert RunPriorAuth's fetch request carries an id-bearing Coverage.
	capturedDTRFetch []byte

	// capturedCRDRequest records the opened (unframed) request plaintext of the
	// crd-order-select leg — TestRunPriorAuth_ProcedureSystem reads it to assert the
	// ServiceRequest RunPriorAuth built carries the code SYSTEM PriorAuthRequest.
	// ProcedureSystem was set to (or the CPT backward-compat default).
	capturedCRDRequest []byte

	// crdAssertionID, when set, makes the CRD leg answer the way a CRD payer
	// does: the requested order returned in an update system action carrying
	// coverage information with this assertion id and crdQuestionnaire
	// (SupportedQuestionnaireCanonical when empty).
	crdAssertionID   string
	crdQuestionnaire string
	// crdAnsweredOrder records the order bytes that answer carried.
	crdAnsweredOrder []byte

	// capturedRequestOperation records, per request TransactionType, the
	// frame's operation header ("" when absent or unframed).
	capturedRequestOperation map[string]string
	// authorizeCalls counts authorization requests.
	authorizeCalls int
	// answerName, if set, maps the request's leg (its flat name) to the name
	// the answer carries; unset, the answer names the leg as the request
	// stated it, as the network's Hub returns it.
	answerName func(txType string) string
	// statedNames is each request's transaction type as the requester stated
	// it, in order, before the stand-in Hub resolves it to its leg.
	statedNames []string
	// answerSubject, if answerSubjectSet, is the subject every answer token
	// names in place of the request token's.
	answerSubject    string
	answerSubjectSet bool

	// capturedAnswerMax records, per request leg (its flat name), the answer
	// limit the requester stated in AnswerMaxBytesHeader ("" when absent).
	capturedAnswerMax map[string]string
	// oversizeLeg, if set, makes the leg of that flat name answer 2xx with one
	// byte more than the requester's answer limit for it, before any sealing.
	oversizeLeg string
}

// responseOpFor mirrors hubsvc.responseOp: the op the response-leg token is pinned
// to, keyed by the request envelope's TransactionType. RunPriorAuth drives the conformant
// -native legs (the minimized leg names were deleted in convergence Phase C).
var paResponseOp = map[string]string{
	"coverage-eligibility":    "eligibility-response",
	"crd-order-select":        "crd-cards",
	"dtr-questionnaire-fetch": "dtr-questionnaire",
	"pas-claim":               "pas-response",
}

func (f *paFakeSubstrate) mint(tok Token) Token {
	tok.Signature = ed25519.Sign(f.signPriv, tokenSigningPayload(tok))
	return tok
}

func (f *paFakeSubstrate) authorizeHandler(w http.ResponseWriter, r *http.Request) {
	f.authorizeCalls++
	var req AuthorizeRequest
	body, _ := io.ReadAll(io.LimitReader(r.Body, MaxRequestBytes))
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	holder := "ext-provider"
	if req.Frame == "payer-coverage" {
		holder = f.payerID
	}
	tok := f.mint(Token{
		Operation:     req.Operation,
		Scope:         "coverage",
		Subject:       req.SubjectPCI,
		Frame:         req.Frame,
		CorrelationID: req.CorrelationID,
		Holder:        holder,
		Expiry:        f.now.Add(time.Hour),
	})
	_ = json.NewEncoder(w).Encode(authorizeResp{Token: tok})
}

// payloadFor returns the response payload bytes for an opened request payload on the
// given transaction type. It is the in-process payer adjudicator: CRD → cards, DTR →
// the lumbar-MRI questionnaire, PAS → an approved ClaimResponse.
func (f *paFakeSubstrate) payloadFor(txType string, reqPlain []byte) []byte {
	switch txType {
	case "crd-order-select":
		if f.malformCards {
			return []byte("this is not json cards {{{")
		}
		if f.crdAssertionID != "" {
			return f.crdSystemActionAnswer(reqPlain)
		}
		ext := `"covered":"covered","paNeeded":"no-auth"`
		if f.paRequired {
			ext = `"covered":"covered","paNeeded":"auth-needed",` +
				`"questionnaires":["` + SupportedQuestionnaireCanonical + `"]`
		}
		return []byte(`{"cards":[{"summary":"PA verdict","indicator":"info",` +
			`"extension":{` + ext + `}}]}`)
	case "dtr-questionnaire-fetch":
		// §6.2: uniform leg shape — the substrate returns a $questionnaire-package
		// collection Bundle wrapping the lumbar-MRI questionnaire the SDK
		// FillQuestionnaire recognizes. RunPriorAuth extracts the bare Questionnaire.
		q := []byte(`{"resourceType":"Questionnaire","url":"` + SupportedQuestionnaireCanonical + `",` +
			`"status":"active","item":[` +
			`{"linkId":"conservative-therapy-weeks","type":"integer"},` +
			`{"linkId":"neuro-deficit","type":"boolean"},` +
			`{"linkId":"prior-imaging","type":"boolean"}]}`)
		pkg, err := BuildQuestionnairePackage(q)
		if err != nil {
			panic("priorauth fake: wrap questionnaire package: " + err.Error())
		}
		return pkg
	case "pas-claim":
		return []byte(`{"resourceType":"ClaimResponse","status":"active","type":{"coding":[{"code":"professional"}]},` +
			`"use":"preauthorization","patient":{"reference":"Patient/X"},"created":"` +
			f.now.UTC().Format(time.RFC3339) + `","insurer":{"reference":"Organization/payer"},` +
			`"outcome":"complete","preAuthRef":"PA-APPROVED-123",` +
			`"preAuthPeriod":{"end":"2026-12-31"}}`)
	}
	return []byte(`{}`)
}

// crdSystemActionAnswer answers a CRD request with its first draft order in
// an update system action (BuildCRDResponse).
func (f *paFakeSubstrate) crdSystemActionAnswer(reqPlain []byte) []byte {
	var req struct {
		Context struct {
			DraftOrders struct {
				Entry []struct {
					Resource json.RawMessage `json:"resource"`
				} `json:"entry"`
			} `json:"draftOrders"`
		} `json:"context"`
	}
	if err := json.Unmarshal(reqPlain, &req); err != nil || len(req.Context.DraftOrders.Entry) == 0 {
		panic("priorauth fake: CRD request has no draft order")
	}
	q := f.crdQuestionnaire
	if q == "" {
		q = SupportedQuestionnaireCanonical
	}
	answer, err := BuildCRDResponse("2.0", CRDResponseInputs{Orders: []CRDOrderCoverage{{
		Order:       req.Context.DraftOrders.Entry[0].Resource,
		Description: "coverage information",
		Coverage: []CoverageInformationInput{{
			Coverage: "Coverage/cov-1", Covered: "covered", PANeeded: "auth-needed",
			DocNeeded: []string{"clinical"}, Questionnaires: []string{q},
			Date: f.now.UTC().Format("2006-01-02"), CoverageAssertionID: f.crdAssertionID,
		}},
	}}})
	if err != nil {
		panic("priorauth fake: build CRD answer: " + err.Error())
	}
	obs, err := ParseCRDResponse(answer)
	if err != nil || len(obs.Orders) != 1 {
		panic("priorauth fake: parse own CRD answer")
	}
	f.crdAnsweredOrder = append([]byte(nil), obs.Orders[0].Order...)
	return answer
}

// routeHandler mimics the Hub+payer for the PA legs: open the request, look up the
// per-leg response op, build the response payload, seal it back to the requester,
// and mint a response token bound to the response ciphertext (AI-2).
func (f *paFakeSubstrate) routeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, MaxRequestBytes))
		env, err := DecodeEnvelope(body)
		if err != nil {
			http.Error(w, "decode", http.StatusBadRequest)
			return
		}
		reqPlain, err := Open(env, f.payerPub, f.payerEnc)
		if err != nil {
			http.Error(w, "open", http.StatusBadRequest)
			return
		}
		corr := env.Metadata.CorrelationID
		// As the network's Hub does: read either name as the leg, act on the
		// flat name, and answer under the name the requester stated.
		stated := env.Metadata.TransactionType
		f.statedNames = append(f.statedNames, stated)
		txType := stated
		if flat, ok := FlatTransactionType(stated); ok {
			txType = flat
		}
		if f.capturedAnswerMax == nil {
			f.capturedAnswerMax = map[string]string{}
		}
		f.capturedAnswerMax[txType] = r.Header.Get(AnswerMaxBytesHeader)
		if f.oversizeLeg != "" && txType == f.oversizeLeg {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(bytes.Repeat([]byte("a"), MaxResponseBytesFor(txType)+1))
			return
		}
		var inTok Token
		_ = json.Unmarshal([]byte(env.Metadata.AuthzToken), &inTok)

		// REQUEST-frame capture (request-frame contract): record whether THIS
		// leg's request arrived framed and, if so, its contractVersion claim —
		// magic-keyed decode, same argument as unframeAnswer/handleInbound.
		if f.capturedRequestFramed == nil {
			f.capturedRequestFramed = map[string]bool{}
		}
		if f.capturedRequestClaim == nil {
			f.capturedRequestClaim = map[string]string{}
		}
		if f.capturedRequestOperation == nil {
			f.capturedRequestOperation = map[string]string{}
		}
		f.capturedRequestOperation[txType] = ""
		if IsFramed(reqPlain) {
			f.capturedRequestFramed[txType] = true
			if hdr, unwrapped, ferr := DecodeHTTPFrame(reqPlain); ferr == nil {
				f.capturedRequestClaim[txType] = hdr.Headers[FrameHeaderContractVersion]
				f.capturedRequestOperation[txType] = hdr.Headers[FrameHeaderOperation]
				reqPlain = unwrapped
			}
		} else {
			f.capturedRequestFramed[txType] = false
		}
		if txType == "dtr-questionnaire-fetch" {
			f.capturedDTRFetch = append([]byte(nil), reqPlain...)
		}
		if txType == "crd-order-select" {
			f.capturedCRDRequest = append([]byte(nil), reqPlain...)
		}

		respOp, ok := paResponseOp[txType]
		if !ok {
			http.Error(w, "unknown tx", http.StatusBadGateway)
			return
		}

		payload := f.payloadFor(txType, reqPlain)
		if f.frameLeg != "" && txType == f.frameLeg {
			framed, ferr := EncodeHTTPFrame(f.frameStatus, "application/fhir+json", f.frameBody)
			if ferr != nil {
				http.Error(w, "frame", http.StatusInternalServerError)
				return
			}
			payload = framed
		} else if f.doStamp && txType == f.stampLeg {
			// contractVersion stamp-verify test seam: seal a SUCCESS answer as a v1 frame
			// carrying (or, when stampToken=="", deliberately omitting) the
			// contractVersion header.
			headers := map[string]string{"Content-Type": "application/fhir+json"}
			if f.stampToken != "" {
				headers[FrameHeaderContractVersion] = f.stampToken
			}
			framed, ferr := EncodeHTTPFrameHeaders(http.StatusOK, headers, payload)
			if ferr != nil {
				http.Error(w, "stamp", http.StatusInternalServerError)
				return
			}
			payload = framed
		}

		answerName := stated
		if f.answerName != nil {
			answerName = f.answerName(txType)
		}
		respMeta := Metadata{
			Sender:          f.payerID,
			Recipient:       env.Metadata.Sender,
			TransactionType: answerName,
			AuthorityFrame:  "payer-coverage",
			Timestamp:       f.now.UTC().Format(time.RFC3339),
			CorrelationID:   corr,
		}
		respEnv, err := Seal(respMeta, payload, f.requesterEnc)
		if err != nil {
			http.Error(w, "seal", http.StatusInternalServerError)
			return
		}
		respHash := sha256.Sum256(respEnv.Ciphertext)
		respTok := f.mint(Token{
			Operation:     respOp,
			Scope:         "coverage",
			Subject:       f.answerSubjectFor(inTok.Subject),
			Frame:         "payer-coverage",
			CorrelationID: corr,
			Holder:        f.payerID,
			PayloadHash:   hex.EncodeToString(respHash[:]),
			Expiry:        f.now.Add(time.Hour),
		})
		respTokJSON, _ := json.Marshal(respTok)
		respEnv.Metadata.AuthzToken = string(respTokJSON)
		out, _ := EncodeEnvelope(respEnv)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}
}

// paTestRig wires the fake substrate's authz + hub servers and returns an Identity +
// the wiring RunPriorAuth needs.
func newPATestRig(t *testing.T, f *paFakeSubstrate) (Identity, Endpoints, Payer, ed25519.PublicKey) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", f.authorizeHandler)
	authzSrv := httptest.NewServer(mux)
	t.Cleanup(authzSrv.Close)

	hubMux := http.NewServeMux()
	hubMux.HandleFunc("/route", f.routeHandler())
	hubSrv := httptest.NewServer(hubMux)
	t.Cleanup(hubSrv.Close)

	id, err := GenerateIdentity("ext-provider")
	if err != nil {
		t.Fatalf("GenerateIdentity: %v", err)
	}
	id.Clock = func() time.Time { return f.now }
	f.requesterEnc = id.EncPub

	return id,
		Endpoints{HubURL: hubSrv.URL, AuthzURL: authzSrv.URL},
		Payer{ID: f.payerID, EncPub: f.payerPub, AuthzPub: signPubOf(f.signPriv)},
		signPubOf(f.signPriv)
}

func signPubOf(priv ed25519.PrivateKey) ed25519.PublicKey {
	return priv.Public().(ed25519.PublicKey)
}

func demoPARequest() PriorAuthRequest {
	cpt, display, icd10 := demoLumbarOrder()
	return PriorAuthRequest{
		ClaimFacts:       testClaimFacts(),
		Member:           "MBR-COVERED",
		DOB:              "1975-04-02",
		Family:           "Johansson",
		NPI:              "9999999999",
		Provider:         testRequestingProvider(),
		Patient:          testMemberPatient("MBR-COVERED"),
		Coverage:         testMemberCoverageSearch("MBR-COVERED"),
		MemberIDSystem:   MemberSystem,
		Clinical:         DemoLumbarContext(),
		ProcedureCPT:     cpt,
		ProcedureDisplay: display,
		DiagnosisICD10:   icd10,
	}
}

// TestRunPriorAuth_Approved drives the full CRD→DTR→PAS happy path: PA required,
// questionnaire filled, claim approved.
func TestRunPriorAuth_Approved(t *testing.T) {
	_, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)

	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: now, paRequired: true,
	}
	id, ep, payer, _ := newPATestRig(t, f)

	res, err := id.RunPriorAuth(context.Background(), http.DefaultClient, ep, payer, demoPARequest())
	if err != nil {
		t.Fatalf("RunPriorAuth: %v", err)
	}
	if res.Outcome != "approved" {
		t.Errorf("Outcome = %q, want approved", res.Outcome)
	}
	if res.PreAuthRef == "" {
		t.Error("PreAuthRef is empty on an approved result")
	}

	// RunPriorAuth's DTR fetch request now carries an id-bearing Coverage
	// (BuildQuestionnaireFetchWithCoverage), not the canonical-only builder — the
	// sent fetch coverage satisfies the qr-required id obligation.
	if len(f.capturedDTRFetch) == 0 {
		t.Fatal("no dtr-questionnaire-fetch request was captured")
	}
	var fetchReq QuestionnaireFetchRequest
	if err := json.Unmarshal(f.capturedDTRFetch, &fetchReq); err != nil {
		t.Fatalf("unmarshal captured dtr fetch request: %v", err)
	}
	if len(fetchReq.Coverage) == 0 {
		t.Fatal("dtr-questionnaire-fetch request Coverage is empty, want an id-bearing Coverage")
	}
	var cov struct {
		ID         string `json:"id"`
		Identifier []struct {
			Value string `json:"value"`
		} `json:"identifier"`
	}
	if err := json.Unmarshal(fetchReq.Coverage, &cov); err != nil {
		t.Fatalf("unmarshal fetch Coverage: %v", err)
	}
	if cov.ID == "" {
		t.Error("fetch Coverage carries no id, want a stamped id (coverage-<member>)")
	}
	if len(cov.Identifier) != 1 || cov.Identifier[0].Value != demoPARequest().Member {
		t.Errorf("fetch Coverage identifier value = %+v, want bare member %q", cov.Identifier, demoPARequest().Member)
	}
}

// TestRunPriorAuth_ProcedureSystem is the plumb-through test PriorAuthRequest.
// ProcedureSystem shipped without: the ServiceRequest RunPriorAuth actually puts on the
// wire must carry the code system the caller set (a mirrored HCPCS family, for instance),
// and an unset ProcedureSystem must default to CPT. Reproduces (and closes) the
// review's mutation: forcing ProcedureSystem to be ignored left every existing test green,
// because none of them inspected the wire bytes this test now does.
func TestRunPriorAuth_ProcedureSystem(t *testing.T) {
	t.Run("explicit HCPCS system flows to the built ServiceRequest", func(t *testing.T) {
		system := crdRequestOrderSystem(t, PriorAuthRequest{
			ClaimFacts: testClaimFacts(),
			Member:     "MBR-COVERED", DOB: "1975-04-02", Family: "Johansson", NPI: "9999999999",
			Provider:         testRequestingProvider(),
			Patient:          testMemberPatient("MBR-COVERED"),
			Coverage:         testMemberCoverageSearch("MBR-COVERED"),
			MemberIDSystem:   MemberSystem,
			ProcedureSystem:  "http://www.cms.gov/Medicare/Coding/HCPCSReleaseCodeSets",
			ProcedureCPT:     "G0151",
			ProcedureDisplay: "Services of a qualified physical therapist in the home health setting, each 15 minutes",
			DiagnosisICD10:   "I63.9",
		})
		if system != "http://www.cms.gov/Medicare/Coding/HCPCSReleaseCodeSets" {
			t.Fatalf("built ServiceRequest code system = %q, want HCPCS", system)
		}
	})
	t.Run("empty ProcedureSystem defaults to CPT (backward-compatible)", func(t *testing.T) {
		system := crdRequestOrderSystem(t, demoPARequest()) // ProcedureSystem unset
		if system != "http://www.ama-assn.org/go/cpt" {
			t.Fatalf("built ServiceRequest code system = %q, want CPT default", system)
		}
	})
}

// crdRequestOrderSystem drives RunPriorAuth's CRD leg for req and returns the
// code.coding[0].system of the ServiceRequest it actually sent — captured off the WIRE
// (paFakeSubstrate.capturedCRDRequest), not re-derived, so this proves what RunPriorAuth
// really built rather than what it was merely asked to build.
func crdRequestOrderSystem(t *testing.T, req PriorAuthRequest) string {
	t.Helper()
	_, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)

	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: now, paRequired: false, // no-pa-required short-circuit: only the CRD leg matters here
	}
	id, ep, payer, _ := newPATestRig(t, f)

	if _, err := id.RunPriorAuth(context.Background(), http.DefaultClient, ep, payer, req); err != nil {
		t.Fatalf("RunPriorAuth: %v", err)
	}
	if len(f.capturedCRDRequest) == 0 {
		t.Fatal("no crd-order-select request was captured")
	}
	var crdReq struct {
		Context struct {
			DraftOrders struct {
				Entry []struct {
					Resource struct {
						Code struct {
							Coding []struct {
								System string `json:"system"`
							} `json:"coding"`
						} `json:"code"`
					} `json:"resource"`
				} `json:"entry"`
			} `json:"draftOrders"`
		} `json:"context"`
	}
	if err := json.Unmarshal(f.capturedCRDRequest, &crdReq); err != nil {
		t.Fatalf("unmarshal captured crd-order-select request: %v", err)
	}
	entries := crdReq.Context.DraftOrders.Entry
	if len(entries) == 0 || len(entries[0].Resource.Code.Coding) == 0 {
		t.Fatalf("captured crd-order-select request carries no draft-order coding: %s", f.capturedCRDRequest)
	}
	return entries[0].Resource.Code.Coding[0].System
}

// TestRunPriorAuth_NoPARequired proves the CRD no-PA branch short-circuits: when the
// payer's cards say paRequired=false, RunPriorAuth returns "no-pa-required" WITHOUT
// touching the DTR or PAS legs (asserted by counting routed legs).
func TestRunPriorAuth_NoPARequired(t *testing.T) {
	_, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)

	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: now, paRequired: false,
	}

	// Count the routed legs by txType so we can prove DTR/PAS never run.
	var legTypes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", f.authorizeHandler)
	authzSrv := httptest.NewServer(mux)
	defer authzSrv.Close()
	hubMux := http.NewServeMux()
	route := f.routeHandler()
	hubMux.HandleFunc("/route", func(w http.ResponseWriter, r *http.Request) {
		// Sniff the txType from the envelope before delegating.
		body, _ := io.ReadAll(io.LimitReader(r.Body, MaxRequestBytes))
		if env, err := DecodeEnvelope(body); err == nil {
			legTypes = append(legTypes, env.Metadata.TransactionType)
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		route(w, r)
	})
	hubSrv := httptest.NewServer(hubMux)
	defer hubSrv.Close()

	id, _ := GenerateIdentity("ext-provider")
	id.Clock = func() time.Time { return now }
	f.requesterEnc = id.EncPub

	res, err := id.RunPriorAuth(context.Background(), http.DefaultClient,
		Endpoints{HubURL: hubSrv.URL, AuthzURL: authzSrv.URL},
		Payer{ID: "payer", EncPub: payerPub, AuthzPub: signPubOf(signPriv)},
		demoPARequest())
	if err != nil {
		t.Fatalf("RunPriorAuth: %v", err)
	}
	if res.Outcome != "no-pa-required" {
		t.Errorf("Outcome = %q, want no-pa-required", res.Outcome)
	}
	if len(legTypes) != 1 || legTypes[0] != "pa.crd-order-select" {
		t.Errorf("no-pa-required must hit ONLY the CRD leg; routed legs = %v", legTypes)
	}
}

// TestRunPriorAuth_LegAttributedError proves a leg failure surfaces a leg-attributed
// error naming the leg + step (e.g. "crd-order-select" / "parse CRD response"), so a caller
// can tell WHICH leg broke.
func TestRunPriorAuth_LegAttributedError(t *testing.T) {
	_, signPriv, _ := ed25519.GenerateKey(rand.Reader)
	payerPub, payerPriv, _ := box.GenerateKey(rand.Reader)
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)

	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: now, paRequired: true, malformCards: true,
	}
	id, ep, payer, _ := newPATestRig(t, f)

	_, err := id.RunPriorAuth(context.Background(), http.DefaultClient, ep, payer, demoPARequest())
	if err == nil {
		t.Fatal("RunPriorAuth should fail when the CRD leg returns malformed cards")
	}
	if !strings.Contains(err.Error(), "crd-order-select") {
		t.Errorf("error %q must name the failing leg (crd-order-select)", err.Error())
	}
}

func TestDemoSupplementalReportFixture(t *testing.T) {
	r := demoSupplementalReport("Patient/MBR-UC04")
	if id, err := r.reportID("Patient/MBR-UC04"); err != nil || id != "dr-uc04-operative" || r.ProvenanceAgent.Value == "" {
		t.Fatalf("demoSupplementalReport incomplete: id %q, err %v, %+v", id, err, r.ProvenanceAgent)
	}
}

// ResumePriorAuth carries the caller's own report and builds none: a report that is
// absent, not a DiagnosticReport, or about another patient than the authorization (its
// subject would point at nothing in the bundle) is refused before anything is sealed (no
// client, no endpoints: a wire call would fail differently).
func TestResumePriorAuth_RefusesAReportItCannotCarry(t *testing.T) {
	id := Identity{HolderID: "provider"}
	resume := PriorAuthResume{
		OriginalCorrelationID: "corr",
		PatientRef:            "Patient/MBR-UC04",
		CoverageRef:           "Coverage/MBR-UC04",
		SubjectPCI:            "pci:abc",
		QRJSON:                []byte(`{"resourceType":"QuestionnaireResponse"}`),
		SRJSON:                []byte(`{"resourceType":"ServiceRequest"}`),
	}
	agent := ProvenanceIdentifier{System: "http://smarthealth.network/ids/holder", Value: "provider"}
	for _, c := range []struct {
		name, report, want string
	}{
		{"no report", "", "SupplementalReport.Report is required"},
		{"whitespace", "  \n", "SupplementalReport.Report is required"},
		{"not JSON", "<DiagnosticReport/>", "is not a JSON object"},
		{"null", "null", "is not a JSON object"},
		{"an array", `[{"resourceType":"DiagnosticReport"}]`, "is not a JSON object"},
		{"another resource", `{"resourceType":"Observation","id":"o","subject":{"reference":"Patient/MBR-UC04"}}`, `is not a DiagnosticReport (resourceType "Observation")`},
		{"no resourceType", `{"id":"o","subject":{"reference":"Patient/MBR-UC04"}}`, "is not a DiagnosticReport (resourceType )"},
		{"an id that is not a string", `{"resourceType":"DiagnosticReport","id":7,"subject":{"reference":"Patient/MBR-UC04"}}`, "id is not a string: 7"},
		{"no subject", `{"resourceType":"DiagnosticReport","id":"dr"}`, `names no subject.reference; it must be the authorization's patient "Patient/MBR-UC04"`},
		{"a subject that is not an object", `{"resourceType":"DiagnosticReport","id":"dr","subject":"Patient/MBR-UC04"}`, "names no subject.reference"},
		{"another patient", `{"resourceType":"DiagnosticReport","id":"dr","subject":{"reference":"Patient/MBR-OTHER"}}`, `is about "Patient/MBR-OTHER", not the authorization's patient "Patient/MBR-UC04": re-point its subject.reference`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := id.ResumePriorAuth(context.Background(), nil, Endpoints{}, Payer{}, resume, SupplementalReport{Report: []byte(c.report), ProvenanceAgent: agent})
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "pas-update-submit: ") {
				t.Fatalf("err %v, want a pas-update-submit refusal naming %q", err, c.want)
			}
		})
	}
}

func TestResumePriorAuth_RequiresProvenance(t *testing.T) {
	id := Identity{HolderID: "provider"} // no keys needed: must fail BEFORE any wire
	resume := PriorAuthResume{
		OriginalCorrelationID: "corr",
		PatientRef:            "Patient/MBR-UC04",
		CoverageRef:           "Coverage/MBR-UC04",
		SubjectPCI:            "pci:abc",
		QRJSON:                []byte(`{"resourceType":"QuestionnaireResponse"}`),
		SRJSON:                []byte(`{"resourceType":"ServiceRequest"}`),
	}
	bad := SupplementalReport{Report: testOwnReport("dr-x", "Patient/MBR-UC04"), ProvenanceAgent: ProvenanceIdentifier{}}
	_, err := id.ResumePriorAuth(context.Background(), nil, Endpoints{}, Payer{}, resume, bad)
	if err == nil {
		t.Fatal("ResumePriorAuth with empty ProvenanceAgent: want a fail-loud error before sealing")
	}
	if !strings.Contains(err.Error(), "ProvenanceAgent") {
		t.Errorf("error = %v, want it to name the missing ProvenanceAgent (FR-32)", err)
	}
}

// TestRunPriorAuth_FramedAppError proves the originator side of frame
// negotiation on a mid-orchestration leg: a frame-capable payer answering the
// PAS leg with a framed non-2xx surfaces an *AppAnswerError (errors.As-able,
// leg-attributed via runLegWithCorr's %w chain) carrying the verbatim payload.
func TestRunPriorAuth_FramedAppError(t *testing.T) {
	_, signPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen sign key: %v", err)
	}
	payerPub, payerPriv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen payer enc: %v", err)
	}
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)

	oo := []byte(`{"resourceType":"OperationOutcome","issue":[{"severity":"error","diagnostics":"claim rejected"}]}`)
	f := &paFakeSubstrate{
		signPriv: signPriv, payerEnc: payerPriv, payerPub: payerPub,
		payerID: "payer", now: now, paRequired: true,
		frameLeg: "pas-claim", frameStatus: 422, frameBody: oo,
	}
	id, ep, payer, _ := newPATestRig(t, f)
	payer.MessageFrames = []string{"v1"}

	_, err = id.RunPriorAuth(context.Background(), http.DefaultClient, ep, payer, demoPARequest())
	var ae *AppAnswerError
	if !errors.As(err, &ae) {
		t.Fatalf("RunPriorAuth error = %v, want errors.As *AppAnswerError", err)
	}
	if ae.Status != 422 || !bytes.Equal(ae.Body, oo) {
		t.Fatalf("AppAnswerError = %+v, want status 422 body %s", ae, oo)
	}
	if !strings.Contains(err.Error(), "pas-submit") {
		t.Errorf("error %q must still name the failing leg (pas-submit)", err.Error())
	}
}

func TestDemoLumbarContexts(t *testing.T) {
	base := DemoLumbarContext()
	if base.ConservativeTherapyWeeks != 6 || !base.PriorImaging || base.NeuroDeficit {
		t.Errorf("DemoLumbarContext: %+v, want the complete 6-week/prior-imaging/no-deficit fill", base)
	}
	surgery := DemoLumbarContextPriorSurgery()
	if !surgery.PriorSurgery || surgery.PriorSurgeryRef == "" {
		t.Error("DemoLumbarContextPriorSurgery: PriorSurgery + its source reference must both be set")
	}
	if surgery.ConservativeTherapyWeeks != base.ConservativeTherapyWeeks {
		t.Errorf("DemoLumbarContextPriorSurgery: weeks = %d, want the base fill's %d (it varies ONE fact)", surgery.ConservativeTherapyWeeks, base.ConservativeTherapyWeeks)
	}
	short := DemoLumbarContextShortTherapy()
	if short.ConservativeTherapyWeeks != 4 {
		t.Errorf("DemoLumbarContextShortTherapy: weeks = %d, want 4 (a materially different second fill)", short.ConservativeTherapyWeeks)
	}
	if short.PriorSurgery {
		t.Error("DemoLumbarContextShortTherapy: must vary ONLY the therapy weeks")
	}
}

// answerSubjectFor is the subject the stand-in payer's answer token names.
func (f *paFakeSubstrate) answerSubjectFor(requestSubject string) string {
	if f.answerSubjectSet {
		return f.answerSubject
	}
	return requestSubject
}
