package shnsdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SmartHealthNetwork/shn-sdk/internal/signedsend"
)

// PriorAuthRequest is the dev-VISIBLE input to RunPriorAuth: the member to prior-auth
// FOR, the ordering NPI, the clinical answers that fill the DTR questionnaire, AND the
// order being prior-authed (procedure + diagnosis). By design, the values a payer reads
// are visible inputs — the order details and the clinical context are both supplied
// here, never hardcoded inside RunPriorAuth. DemoLumbarContext supplies a complete demo
// clinical fill; the order itself should name one of the reference payer's advertised
// families (e.g. L8000/E0431), never a code the network does not handle.
//
// A conformant payer keys its verdict on the ORDER (the requested-service code) and its
// own policy, never on this SDK's fixture answers; the clinical context exists so the
// QuestionnaireResponse this flow puts on the wire carries real, attributable content.
type PriorAuthRequest struct {
	Member string
	DOB    string
	Family string
	// NPI is the ordering practitioner's NPI. A coverage check built from your
	// own records (Patient and Coverage below) names the ordering practitioner
	// as Practitioner/<NPI> and requires it; the claim names it too.
	NPI string
	// Clinical drives the DTR FillQuestionnaire answers.
	Clinical ClinicalContext
	// The order being prior-authed. ProcedureSystem is the code SYSTEM: "" defaults to
	// CPT (systemCPT) so every EXISTING caller that set
	// only ProcedureCPT/ProcedureDisplay/DiagnosisICD10 is unaffected. Set it to the HCPCS
	// system URI to prior-auth one of the mirrored families (all HCPCS) — a
	// discovery descriptor's advertised persona.Order names both the system and the code.
	ProcedureSystem  string
	ProcedureCPT     string
	ProcedureDisplay string
	DiagnosisICD10   string
	// Patient is your own Patient resource for the member; its id is the member id,
	// the id the payer resolves the patient by. Coverage is your own Coverage
	// search result for that patient: a searchset Bundle holding the member's
	// Coverage and the payor Organization it names.
	//
	// BOTH ARE REQUIRED. A prior authorization is made under a policy and names
	// the payer and the member: the payer locates the policy from the Coverage the
	// claim names, matches any later inquiry against the Coverage it stored, and
	// scopes that inquiry's search by the payer organization the claim named. A
	// claim carrying records this package made up is one no inquiry of yours can
	// find again, so nothing here invents them and RunPriorAuth refuses before it
	// sends anything. The search result must include the payor Organization its
	// Coverage names — that is the payer the claim carries.
	//
	// (Through v0.50.x a request could omit both and still run a coverage check;
	// that request now fails before its first leg. It is a breaking change, and
	// deliberately not a silent one.)
	//
	// The coverage check is a CDS Hooks order-sign request (the order is signed
	// and goes on to prior authorization) built from these records with
	// BuildCRDRequest, and it names no FHIR server.
	Patient  []byte
	Coverage []byte
	// Provider is your own record for the party requesting the authorization: an
	// Organization or a PractitionerRole, carrying its NPI. It is REQUIRED for the
	// prior-authorization leg and rides the claim as a resolvable entry the
	// Claim's provider references.
	//
	// A payer matches a later inquiry on the member id plus the ordering or
	// rendering provider identifier, so a claim that identifies no provider is one
	// no conformant inquiry can find again. Pass the record your own system holds;
	// nothing here invents one.
	Provider []byte
	// MemberIDSystem is the namespace your own records name this member under.
	// It is optional: it is read from your Patient record, whose member
	// identifier the claim carries, because a payer matches a claim, and any
	// later inquiry about it, on the member id. Stating a different namespace
	// than your own record does is an error.
	MemberIDSystem string
	// Hook is the CDS Hooks hook of a coverage check built from your own
	// records: "order-sign" (the default: the order is signed and goes on to
	// prior authorization) or "order-select" (the order is still being chosen;
	// the request selects it). Any other hook, or a hook without Patient and
	// Coverage, is an error.
	Hook string
	// ProceedOnNotCovered keeps the flow running past a CRD card that says the service
	// is NOT covered, so the requester gets the payer's FORMAL determination (a PAS
	// denial with its rationale) rather than stopping at the advisory card. Default
	// false: a not-covered card is terminal and RunPriorAuth returns Outcome
	// "not-covered" (the originator's own stop, no PAS leg). Same semantics as the
	// substrate originator's proceedOnNotCovered.
	ProceedOnNotCovered bool
	// ClaimFacts are the request's own facts the claim states — its type,
	// priority, service category, and (optional at the line this orchestrator
	// submits, PAS 2.0) place of service and request type — read from your own
	// records. ClaimType, Priority and ServiceCategory are REQUIRED: the order
	// this orchestrator builds states none of them, and nothing here supplies
	// one, so RunPriorAuth refuses before its first leg without them (see
	// PASClaimFacts and ErrPASClaimFactAbsent). The shn CLI fills them from the
	// discovery descriptor's persona order, or from its flags.
	ClaimFacts PASClaimFacts
}

// DemoLumbarContext returns the complete ClinicalContext for the demo lumbar-MRI
// questionnaire: 6 weeks of conservative therapy, prior imaging present, no neuro
// deficit. It fills every leaf the demo questionnaire declares, so the QR this SDK puts
// on the wire is fully answered and every answer carries its DTR information-origin
// attribution. It is fixture data for the demo questionnaire — not a policy input.
func DemoLumbarContext() ClinicalContext {
	return ClinicalContext{
		ConditionCode:            "M51.16",
		ConditionRef:             "Condition/cond-m5116",
		ConservativeTherapyWeeks: 6,
		ConservativeTherapyRef:   "Observation/obs-pt-weeks",
		ConservativeDate:         "2026-05-20",
		NeuroDeficit:             false,
		NeuroDeficitRef:          "Observation/obs-neuro",
		PriorImaging:             true,
		PriorImagingRef:          "DiagnosticReport/dr-xray",
	}
}

// DemoLumbarContextPriorSurgery is DemoLumbarContext plus a prior lumbar surgery — the
// fill a member with an operative history produces. It is the context the pended→amend
// exercise uses, because the amend carries that surgery's operative DiagnosticReport (the
// report your own system holds, in a SupplementalReport — this package builds none); the PEND itself comes from the payer's own policy on the order, never from this
// field.
func DemoLumbarContextPriorSurgery() ClinicalContext {
	cc := DemoLumbarContext()
	cc.PriorSurgery = true
	cc.PriorSurgeryRef = "Procedure/proc-laminectomy"
	return cc
}

// DemoLumbarContextShortTherapy is DemoLumbarContext with only 4 weeks of conservative
// therapy — the fill a member early in their treatment course produces. Kept as a
// SECOND, materially different fill so callers can exercise the questionnaire with more
// than one answer set; it is not a verdict lever.
func DemoLumbarContextShortTherapy() ClinicalContext {
	cc := DemoLumbarContext()
	cc.ConservativeTherapyWeeks = 4
	return cc
}

// RunPriorAuth runs a full prior-authorization through the substrate — the
// CRD→DTR→PAS orchestrator — and returns the outcome. It drives three sealed
// round-trips, each via runLeg (the RunEligibility sealed-leg template):
//
//	LEG 1 CRD  provider-tpo/crd-order-select → payer-coverage/crd-cards
//	           (no-PA-required short-circuits here; DTR/PAS never run)
//	LEG 2 DTR  provider-tpo/dtr-questionnaire-fetch → payer-coverage/dtr-questionnaire
//	LEG 3 PAS  provider-tpo/pas-claim → payer-coverage/pas-response
//
// The DTR leg sends the $questionnaire-package input Parameters as a framed
// questionnaire-package operation when the payer declares RequestFrameV1Op, and
// the older questionnaire envelope otherwise.
//
// The order (procedure/diagnosis) and the clinical answers come from req — dev-visible
// inputs, never conjured here. Every error is leg-attributed
// ("<leg>: <step>: <err>") so a caller can tell which leg + step broke. Authority is
// evaluated per leg (each round-trip mints + verifies its own token bound to its
// ciphertext, AI-2/AI-11). It uses ONLY the SDK's own primitives (no platform-internal packages).
func (id Identity) RunPriorAuth(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, req PriorAuthRequest) (PriorAuthResult, error) {
	return id.RunPriorAuthWith(ctx, c, ep, payer, req)
}

// RunPriorAuthWith is RunPriorAuth with options. With WithWait(d) and
// WithInquiryRecords, a pended decision is followed up with inquiries for up
// to d (see WithWait); the result is the payer's latest decision, which may
// still be pended. Reaching the wait bound is not an error.
func (id Identity) RunPriorAuthWith(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, req PriorAuthRequest, opts ...PriorAuthOption) (PriorAuthResult, error) {
	o, err := priorAuthOptionsOf(opts)
	if err != nil {
		return PriorAuthResult{}, err
	}
	if c == nil {
		c = http.DefaultClient
	}
	res, err := id.runPriorAuth(ctx, c, ep, payer, req)
	if err != nil {
		return res, err
	}
	return id.followUp(ctx, c, ep, payer, res, o)
}

// requirePriorAuthRecords refuses a prior authorization whose caller supplied no
// records of its own, naming which one is missing.
//
// It is the precondition, not a restatement of the builders: every one of these
// is separately refused deeper in, but by then the coverage check has been sent
// and the caller reads a failure about the claim rather than about its inputs.
func requirePriorAuthRecords(req PriorAuthRequest) error {
	switch {
	case len(bytes.TrimSpace(req.Patient)) == 0:
		return errors.New("prior authorization: your own Patient record for this member is required (PriorAuthRequest.Patient): a payer matches a claim, and any later inquiry about it, on the member id")
	case len(bytes.TrimSpace(req.Coverage)) == 0:
		return errors.New("prior authorization: your own Coverage search result for this member is required (PriorAuthRequest.Coverage), including the payor Organization it names: a payer locates the policy from the coverage a claim names, and scopes a later inquiry by the payer the claim named")
	case len(bytes.TrimSpace(req.Provider)) == 0:
		return errors.New("prior authorization: your own record for the requesting provider is required (PriorAuthRequest.Provider): a payer matches an inquiry on the member id plus the ordering or rendering provider identifier")
	}
	if _, err := payerOrgFromCoverageSearch(req.Coverage); err != nil {
		return fmt.Errorf("prior authorization: %w", err)
	}
	// The claim's own facts, by the rule the PAS build applies at the line
	// this orchestrator submits (2.0): a request the build would refuse sends
	// nothing, not even the coverage check.
	if err := CheckPASClaimFactsAtLine("2.0", req.ClaimFacts); err != nil {
		return fmt.Errorf("prior authorization: %w", err)
	}
	return nil
}

func (id Identity) runPriorAuth(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, req PriorAuthRequest) (PriorAuthResult, error) {
	// Resolve the patient PCI (AI-5) — the same patient binds every leg's token. A
	// blank member id names no patient: nothing is sent for it, and that is said
	// before any missing record is.
	pci, err := ResolvePCIStrict(req.Member, req.DOB, req.Family)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("prior authorization: %w", err)
	}

	// The records this flow cannot invent, checked BEFORE the first leg is sent.
	//
	// They were required all along — a claim is made under a policy, names the
	// payer and identifies the member — but the refusal used to surface three legs
	// in, at the claim builder, after the coverage check had already been sent. A
	// caller that supplies none of them now learns so before anything leaves.
	if err := requirePriorAuthRecords(req); err != nil {
		return PriorAuthResult{}, err
	}
	patientRef := "Patient/" + req.Member
	coverageRef := "Coverage/" + req.Member

	// The CRD-leg inputs: the draft order (ServiceRequest) + the Coverage prefetch.
	// Built from the dev-visible order in req, not hardcoded.
	procSystem := req.ProcedureSystem
	if procSystem == "" {
		procSystem = systemCPT // backward-compat default (older callers never set this)
	}
	srJSON, err := BuildServiceRequestCoded(procSystem, req.ProcedureCPT, req.ProcedureDisplay, req.DiagnosisICD10, patientRef)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("crd-order-select: build service request: %w", err)
	}
	// The payer this whole flow is made under is the one the caller's own Coverage
	// names: the CRD prefetch, the questionnaire request and the claim all carry the
	// caller's own records, and a payer that maps payer identity at its edge refuses
	// any other. The identity is read the way the questionnaire request's payer will
	// read it, so a payor reference that payer cannot resolve is refused before any leg.
	if _, err := dtrPayerIdentity(req.Coverage); err != nil {
		return PriorAuthResult{}, fmt.Errorf("prior authorization: %w", err)
	}

	// LEG 1 — CRD on the crd-order-select leg (which carries order-sign and
	// order-select), built from the caller's own records.
	crdReq, err := priorAuthCRDRequest(req, srJSON, patientRef)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("crd-order-select: %w", err)
	}
	crdResp, err := id.runLeg(ctx, c, ep, payer, pci,
		"crd-order-select", "crd-order-select", "crd-cards", crdReq)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("crd-order-select: %w", err)
	}
	// The payer's coverage information: an update system action on the order (or, from a
	// payer on an earlier build, the card extension object ParseCRDResponse also reads).
	obs, err := ParseCRDResponse(crdResp)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("crd-order-select: parse CRD response: %w", err)
	}
	cov, ok := obs.Primary()
	if !ok {
		return PriorAuthResult{}, fmt.Errorf("crd-order-select: the CRD response carries no coverage information")
	}
	// A NOT-COVERED verdict is its own outcome, distinct from "no PA needed" — both
	// skip the PA legs, but one says "go ahead, no authorization required" and the other
	// says "this plan does not cover this service". Collapsing them (as this flow did
	// before v0.46.0) reported a coverage refusal as a green no-PA-required.
	if cov.Covered == CoveredNotCovered {
		if !req.ProceedOnNotCovered {
			return PriorAuthResult{Outcome: "not-covered"}, nil
		}
		// Proceed to get the payer's FORMAL determination. A not-covered card carries no
		// questionnaire, so there is no DTR leg to run: submit the claim as-is and let the
		// payer's ClaimResponse carry the denial and its rationale.
		return id.submitPriorAuthClaim(ctx, c, ep, payer, pci, req, srJSON, patientRef, coverageRef, nil)
	}
	if !cov.PARequired() {
		// No PA needed for this order — terminal, short-circuit (no DTR/PAS legs).
		return PriorAuthResult{Outcome: "no-pa-required"}, nil
	}
	if !cov.NeedsDTR() {
		return PriorAuthResult{}, fmt.Errorf("shnsdk: PA-required card carried no questionnaire")
	}
	canonical := StripCanonicalVersion(cov.Questionnaires[0])

	// LEG 2 — DTR questionnaire fetch + local auto-fill. The Coverage this leg carries
	// is the caller's own record — the first Coverage of its search result, the same
	// record the CRD leg sent, naming the caller's payer — with the payor Organization
	// that result carries beside it. requirePriorAuthRecords and dtrPayerIdentity have
	// already refused a result that carries no such pair or one the payer cannot
	// resolve, so both are read here, never built. A 2.2 (qr-required) responder derives
	// the QR shell's coverage reference from Coverage.id and needs one that is stable per
	// request, so this client re-keys its own copy of the record to coverage-<member>
	// (withResourceID) rather than send the id the record carries in the caller's system.
	dtrCov, payorOrg, ok := coverageAndPayorFromSearch(req.Coverage)
	if !ok || payorOrg == nil {
		return PriorAuthResult{}, errors.New("prior authorization: your Coverage search result carries no Coverage naming a payer organization")
	}
	dtrCovJSON, err := withResourceID(dtrCov, "coverage-"+req.Member)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: stamp coverage id: %w", err)
	}
	var dtrResp []byte
	if SupportsRequestFrameV1Op(payer.RequestFrames) {
		// A payer that accepts framed DTR operations receives the
		// $questionnaire-package input itself: the Coverage, the payer's own
		// updated order, the questionnaire canonical exactly as the payer
		// stated it (a |version kept), and the payer's assertion id as context.
		pkgIn := QuestionnairePackageInputs{
			Coverages:      [][]byte{dtrCovJSON},
			Questionnaires: cov.Questionnaires[:1],
		}
		// The payor Organization the Coverage names by reference travels with it,
		// read from the caller's own search result, so the payer can read whose
		// coverage this is.
		pkgIn.Referenced = [][]byte{payorOrg}
		if order, ci, ok := primaryCoverageOrder(obs); ok {
			if len(order.Order) > 0 {
				pkgIn.Orders = [][]byte{order.Order}
			}
			pkgIn.Context = ci.CoverageAssertionID
		}
		pkg, err := BuildQuestionnairePackageParameters(LineOf(ContractPADTR20), pkgIn)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: build questionnaire-package request: %w", err)
		}
		dtrResp, err = id.runOperationLeg(ctx, c, ep, payer, pci,
			"dtr-questionnaire-fetch", "dtr-questionnaire-fetch", "dtr-questionnaire",
			FrameOperationQuestionnairePackage, pkg.Body)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: %w", err)
		}
	} else {
		// A payer that has not declared framed DTR operations receives the
		// older questionnaire envelope, which carries the canonical without its
		// version.
		dtrReq, err := BuildQuestionnaireFetchWithCoverage(canonical, dtrCovJSON)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: build fetch request: %w", err)
		}
		dtrResp, err = id.runLeg(ctx, c, ep, payer, pci,
			"dtr-questionnaire-fetch", "dtr-questionnaire-fetch", "dtr-questionnaire", dtrReq)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: %w", err)
		}
	}
	// §6.2: the DTR-fetch leg responds with a $questionnaire-package collection Bundle;
	// extract the bare Questionnaire (strict, package-only — no dual-shape tolerance)
	// before the F5 canonical check + auto-fill.
	questionnaireJSON, err := ExtractQuestionnaireFromPackage(dtrResp)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: %w", err)
	}
	fetchedURL, err := ParseQuestionnaireURL(questionnaireJSON)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: parse questionnaire url: %w", err)
	}
	if fetchedURL != canonical {
		// Canonical-substitution guard (F5): the fetched questionnaire must be the one
		// the CRD card advertised, else the payer swapped questionnaires under us.
		return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: fetched questionnaire %q != advertised canonical %q", fetchedURL, canonical)
	}
	qc := QRContext{
		PatientRef:  patientRef,
		CoverageRef: coverageRef,
		OrderRef:    "ServiceRequest/sr-" + req.Member,
		Authored:    id.now(),
	}
	// Auto-fill ONLY the one questionnaire this package ships prefill logic for. A payer
	// running real Da Vinci advertises its OWN questionnaires; for those the honest answer
	// is a zero-answer shell naming what the payer advertised, never invented answers
	// (BuildQuestionnaireResponseShell). The clinician — or an operated $populate engine on
	// the requester's side — authors the content.
	var qrJSON []byte
	if fetchedURL == SupportedQuestionnaireCanonical {
		qrJSON, err = FillQuestionnaire(questionnaireJSON, req.Clinical, qc)
	} else {
		qrJSON, err = BuildQuestionnaireResponseShell(questionnaireJSON, qc)
	}
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("dtr-questionnaire-fetch: build questionnaire response: %w", err)
	}

	// LEG 3 — PAS submit.
	return id.submitPriorAuthClaim(ctx, c, ep, payer, pci, req, srJSON, patientRef, coverageRef, qrJSON)
}

// priorAuthOrderID is the id the coverage check gives the order it builds.
func priorAuthOrderID(member string) string { return "sr-" + member }

// priorAuthCRDRequest is RunPriorAuth's coverage check request: an order-sign
// (or, when req.Hook says so, order-select) request from req's own Patient and
// Coverage, which requirePriorAuthRecords has already required.
func priorAuthCRDRequest(req PriorAuthRequest, srJSON []byte, patientRef string) ([]byte, error) {
	switch {
	case len(req.Patient) == 0 || len(req.Coverage) == 0:
		return nil, errors.New("PriorAuthRequest.Patient and PriorAuthRequest.Coverage are set together")
	case req.NPI == "":
		return nil, errors.New("PriorAuthRequest.NPI names the ordering practitioner and is required")
	case req.Hook != "" && req.Hook != "order-sign" && req.Hook != "order-select":
		return nil, fmt.Errorf("PriorAuthRequest.Hook %q is not order-sign or order-select", req.Hook)
	}
	hook := req.Hook
	if hook == "" {
		hook = "order-sign"
	}
	order, err := withResourceID(srJSON, priorAuthOrderID(req.Member))
	if err != nil {
		return nil, fmt.Errorf("build order: %w", err)
	}
	var instance [16]byte
	if _, err := rand.Read(instance[:]); err != nil {
		return nil, fmt.Errorf("generate hook instance: %w", err)
	}
	instance[6] = instance[6]&0x0f | 0x40
	instance[8] = instance[8]&0x3f | 0x80
	h := hex.EncodeToString(instance[:])
	hookInstance := h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	draft := append(append([]byte(`{"resourceType":"Bundle","type":"collection","entry":[{"fullUrl":`),
		cdexJSONString(collectionEntryFullURL(hookInstance+"/draftOrders", 0, priorAuthOrderID(req.Member)))...), `,"resource":`...)
	draft = append(append(draft, order...), "}]}"...)
	in := CRDRequestInputs{
		Hook:         hook,
		HookInstance: hookInstance,
		UserID:       "Practitioner/" + req.NPI,
		DraftOrders:  draft,
		Patient:      req.Patient,
		Coverage:     req.Coverage,
	}
	if hook == "order-select" {
		in.Selections = []string{"ServiceRequest/" + priorAuthOrderID(req.Member)}
	}
	out, err := BuildCRDRequest(in)
	if err != nil {
		return nil, fmt.Errorf("build %s request: %w", hook, err)
	}
	return out, nil
}

// primaryCoverageOrder returns the order and coverage information that
// CRDObservation.Primary reads.
func primaryCoverageOrder(obs CRDObservation) (CRDObservedOrder, CoverageInformation, bool) {
	for _, order := range obs.Orders {
		for _, ci := range order.Coverage {
			return order, ci, true
		}
	}
	return CRDObservedOrder{}, CoverageInformation{}, false
}

// submitPriorAuthClaim is RunPriorAuth's LEG 3: build the conformant PAS $submit bundle
// and run the sealed pas-claim round-trip, returning the parsed outcome (with a resume
// handle on a pend). qrJSON may be nil — a payer whose card advertised no questionnaire
// gets a claim with no QuestionnaireResponse entry (the builder's documented
// no-questionnaire lane), which is the shape the ProceedOnNotCovered path submits to
// obtain a FORMAL determination after an advisory not-covered card.
func (id Identity) submitPriorAuthClaim(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, pci string, req PriorAuthRequest, srJSON []byte, patientRef, coverageRef string, qrJSON []byte) (PriorAuthResult, error) {
	var pasCorrRaw [16]byte
	if _, err := rand.Read(pasCorrRaw[:]); err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: generate claim correlation id: %w", err)
	}
	pasCorr := hex.EncodeToString(pasCorrRaw[:])
	// The namespace your own records name this member under. It is READ from the
	// Patient you supplied, never assumed: a payer matches a prior authorization
	// on the member id, and a claim whose Patient identifies nobody is stored
	// under a member the payer cannot find again.
	memberSystem := req.MemberIDSystem
	if len(req.Patient) > 0 {
		fromRecord, err := memberIdentifierSystemOf(req.Patient, req.Member)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("pas-submit: %w", err)
		}
		if memberSystem != "" && memberSystem != fromRecord {
			return PriorAuthResult{}, fmt.Errorf("pas-submit: PriorAuthRequest.MemberIDSystem is %q and your own Patient record names the member under %q", memberSystem, fromRecord)
		}
		memberSystem = fromRecord
	}
	if memberSystem == "" {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: %w", errMemberIDSystemRequired)
	}
	// The payer this claim names: the Organization your own Coverage search result
	// names as payor. Read from the records you supplied, never minted — the payer
	// scopes a later inquiry's search by the insurer, so a claim naming a payer
	// organization this package invented is one your inquiry can never match.
	insurer, err := payerOrgFromCoverageSearch(req.Coverage)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: %w", err)
	}
	// The claim is made under the payer the caller's own Coverage names.
	payerIdentity, err := ParseCoveragePayer(req.Coverage, nil)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: your Coverage search result names no payer identity: %w", err)
	}
	bundleJSON, err := BuildConformantClaimBundleExact(ConformantClaimInputs{
		QR:             qrJSON,
		SR:             srJSON,
		Provider:       req.Provider,
		Coverage:       req.Coverage,
		Insurer:        insurer,
		PatientRef:     patientRef,
		CoverageRef:    coverageRef,
		MemberID:       req.Member,
		MemberIDSystem: memberSystem,
		Corr:           pasCorr,
		Created:        id.now(),
		PASClaimFacts:  req.ClaimFacts,
		// The same reason ResumePriorAuth sets it: a real payer resolves references
		// against the absolute entry fullUrls of the bundle it was handed, and refuses
		// a relative one it cannot find (the payer Organization rides as a resolvable
		// entry on every call).
		AbsoluteRefs: true,
		Payer:        payerIdentity,
	})
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: build claim bundle: %w", err)
	}
	// Pass pasCorr as the envelope correlationID so the payer ledger keys the
	// pended claim on the same value the ClaimUpdate's Claim.related references
	// (pasCorr). The substrate's own originate path does the same. The conformant
	// pas-claim leg/op are the only PA-submit contract (the minimized
	// pas-claim leg + pas-submit op have been removed).
	pasResp, err := id.runLegWithCorr(ctx, c, ep, payer, pci,
		"pas-claim", "pas-submit", "pas-response", pasCorr, bundleJSON)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: %w", err)
	}
	result, err := parsePASOutcome(pasResp)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-submit: parse claim response: %w", err)
	}
	if result.Outcome == "pended" {
		cont, err := NewPriorAuthContinuation(LineOf(ContractPAPAS20), payer.ID, req.Member, bundleJSON, pasResp)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("pas-submit: record continuation: %w", err)
		}
		// Fill the serializable resume handle from this leg's context: the
		// submit correlation the ClaimUpdate.related[] references, the bound subject,
		// the submit QR/SR the update re-includes unchanged, and the
		// continuation facts an inquiry needs.
		// The record an amendment of this submission needs, read off the
		// bytes sent (the submitted Claim, as sent). The handle
		// carries it beside the records the amendment re-sends; the
		// continuation, which carries no clinical content, does not.
		submission, err := PASPriorClaimOf(bundleJSON)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("pas-submit: record the submission: %w", err)
		}
		facts := req.ClaimFacts
		result.Resume = &PriorAuthResume{
			Continuation:          &cont,
			ClaimFacts:            &facts,
			Submission:            &submission,
			OriginalCorrelationID: pasCorr,
			PatientRef:            patientRef,
			CoverageRef:           coverageRef,
			MemberID:              req.Member,
			MemberIDSystem:        memberSystem,
			SubjectPCI:            pci,
			QRJSON:                json.RawMessage(qrJSON),
			SRJSON:                json.RawMessage(srJSON),
			ProviderJSON:          json.RawMessage(req.Provider),
			CoverageJSON:          json.RawMessage(req.Coverage),
			NeededItems:           result.NeededItems,
			PendedResponse:        json.RawMessage(pasResp),
		}
	}
	return result, nil
}

// runLeg runs ONE sealed request/response round-trip through the substrate and
// returns the decrypted response payload. It is the generalization of RunEligibility's
// sealed-leg plumbing: resolve nothing (caller passes pci) → seal the payload (AI-2:
// seal-then-authorize) → Authorize the request leg bound to sha256hex(ciphertext) →
// route through the Hub → assert envelope metadata → VerifyBound the response leg →
// Open. Every error names the STEP (so the caller can prefix the leg). The request
// frame is always "provider-tpo"; the response frame is always "payer-coverage" (the
// payer-side frame the network's leg taxonomy names for every payer response).
//
//	txType  — the leg's flat name (e.g. "crd-order-select", "pas-claim"); the envelope
//	          carries its prefixed name (e.g. "pa.crd-order-select")
//	reqOp   — request-leg authz operation (e.g. "crd-order-select", "pas-submit")
//	respOp  — response-leg authz operation (e.g. "crd-cards", "pas-response")
func (id Identity) runLeg(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, pci, txType, reqOp, respOp string, payload []byte) ([]byte, error) {
	var corrRaw [16]byte
	if _, err := rand.Read(corrRaw[:]); err != nil {
		return nil, fmt.Errorf("generate correlation id: %w", err)
	}
	return id.runLegWithCorr(ctx, c, ep, payer, pci, txType, reqOp, respOp, hex.EncodeToString(corrRaw[:]), payload)
}

// contractTokenForTxType returns the request-frame contract-version claim (the
// request-frame contract) — the token this SDK's request at txType is BUILT at, or "" for a version-neutral leg
// (coverage-eligibility — mirrors the gateway's paCatalog "" Contract). This SDK does
// NOT do per-line content negotiation: every Build* helper the PA-chain legs use
// targets a single fixed native line (BuildClaimResponseExact's "speaks PAS line 2.0"
// comment is the precedent), so the token is a static per-leg constant rather than a
// selected one. It is used BOTH to frame the request (toward a requestFrames-
// declaring payer) and as the expected stamp on that leg's response
// (unframeAnswer's stamp verify) — the same token both directions, exactly like the
// gateway's roundTripInner reads content.ProfileID for both.
func contractTokenForTxType(txType string) string {
	switch txType {
	case "crd-order-select":
		return ContractPACRD20
	case "dtr-questionnaire-fetch":
		return ContractPADTR20
	case "pas-claim", "pas-claim-update", "pas-claim-inquire":
		return ContractPAPAS20
	default:
		return ""
	}
}

// runLegWithCorr is runLeg with a caller-supplied correlationID. Used when the
// envelope correlationID must equal the bundle's own claim correlation — specifically
// the pas-claim leg, where the payer ledger keys the pended claim on the ENVELOPE
// correlationID and the follow-up ClaimUpdate's Claim.related references it by the
// same value (pasCorr). All other legs use runLeg (fresh random correlation each leg).
func (id Identity) runLegWithCorr(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, pci, txType, reqOp, respOp, correlationID string, payload []byte) ([]byte, error) {
	return id.runLegFramed(ctx, c, ep, payer, pci, txType, reqOp, respOp, correlationID, "", payload)
}

// runOperationLeg is runLeg for a framed DTR operation: the request is sealed
// as a v1 frame whose operation header names the operation the payload is
// the input of. It refuses, before anything is authorized or sent, an
// operation this library does not define and a payer that has not declared
// RequestFrameV1Op (ErrFramedDTRUnsupported) — such a payer would drop the
// header and misread the body.
func (id Identity) runOperationLeg(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, pci, txType, reqOp, respOp, operation string, payload []byte) ([]byte, error) {
	switch {
	case txType != "dtr-questionnaire-fetch":
		return nil, fmt.Errorf("the operation header is not defined for %s", txType)
	case operation != FrameOperationQuestionnairePackage && operation != FrameOperationNextQuestion:
		return nil, fmt.Errorf("unsupported DTR operation %q", operation)
	case !SupportsRequestFrameV1Op(payer.RequestFrames):
		return nil, fmt.Errorf("%w: payer %s does not declare request frame %s", ErrFramedDTRUnsupported, payer.ID, RequestFrameV1Op)
	}
	var corrRaw [16]byte
	if _, err := rand.Read(corrRaw[:]); err != nil {
		return nil, fmt.Errorf("generate correlation id: %w", err)
	}
	return id.runLegFramed(ctx, c, ep, payer, pci, txType, reqOp, respOp, hex.EncodeToString(corrRaw[:]), operation, payload)
}

// runLegFramed is the shared leg runner. operation is "" except for a framed
// DTR operation (runOperationLeg has checked the payer declares it).
func (id Identity) runLegFramed(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, pci, txType, reqOp, respOp, correlationID, operation string, payload []byte) ([]byte, error) {
	now := id.now()

	// REQUEST-line claim (request-frame contract, published-SDK parity —
	// v0.38.0): frame the request IFF this leg maps to a contract AND the payer's
	// registry entry declares requestFrames v1 — a payer that never declares it
	// gets a BYTE-IDENTICAL bare request (same rule + status-200 inert filler as
	// the gateway's roundTripInner). The claim rides INSIDE the seal (AI-2's
	// Hub-payload-blindness is unaffected — this wraps `payload` before Seal).
	contractToken := contractTokenForTxType(txType)
	if operation != "" || (contractToken != "" && SupportsRequestFrameV1(payer.RequestFrames)) {
		headers := map[string]string{
			"Content-Type":             "application/fhir+json",
			FrameHeaderContractVersion: contractToken,
		}
		if operation != "" {
			headers[FrameHeaderOperation] = operation
		}
		framed, ferr := EncodeHTTPFrameHeaders(http.StatusOK, headers, payload)
		if ferr != nil {
			return nil, fmt.Errorf("encode request frame: %w", ferr)
		}
		payload = framed
	}

	// The envelope names the leg by its workstream-prefixed name, which every
	// network's Hub reads (PARTICIPANT_PROTOCOL.md §4.3); the Hub forwards the
	// flat name to the payer and returns the answer under this one.
	wireName, ok := PrefixedTransactionType(txType)
	if !ok {
		return nil, fmt.Errorf("%q names no leg", txType)
	}

	// Seal FIRST so the ciphertext exists (AI-2: seal-then-authorize).
	meta := Metadata{
		Sender:          id.HolderID,
		Recipient:       payer.ID,
		TransactionType: wireName,
		AuthorityFrame:  "provider-tpo",
		Timestamp:       now.UTC().Format(time.RFC3339),
		CorrelationID:   correlationID,
	}
	env, err := Seal(meta, payload, payer.EncPub)
	if err != nil {
		return nil, fmt.Errorf("seal envelope: %w", err)
	}

	// Authorize the request leg bound to THIS ciphertext.
	reqHash := sha256.Sum256(env.Ciphertext)
	tok, err := id.Authorize(ctx, c, ep.AuthzURL, AuthorizeRequest{
		Frame:         "provider-tpo",
		Operation:     reqOp,
		SubjectPCI:    pci,
		CorrelationID: correlationID,
		PayloadHash:   hex.EncodeToString(reqHash[:]),
	})
	if err != nil {
		return nil, fmt.Errorf("authorize request leg: %w", err)
	}
	tokJSON, err := json.Marshal(tok)
	if err != nil {
		return nil, fmt.Errorf("marshal authz token: %w", err)
	}
	env.Metadata.AuthzToken = string(tokJSON)
	envBytes, err := EncodeEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("encode envelope: %w", err)
	}

	// Route through the Hub (carries a holder assertion for audience "hub").
	hubAssertion, err := id.Assertion("hub", now, MaxAssertionTTL)
	if err != nil {
		return nil, fmt.Errorf("build hub assertion: %w", err)
	}
	hubReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.HubURL+"/route", bytes.NewReader(envBytes))
	if err != nil {
		return nil, fmt.Errorf("build /route request: %w", err)
	}
	hubReq.Header.Set("Content-Type", "application/json")
	// The largest answer envelope this requester reads on the leg, stated so
	// that it is never sent a larger one.
	answerLimit := MaxResponseBytesFor(txType)
	hubReq.Header.Set(AnswerMaxBytesHeader, strconv.Itoa(answerLimit))

	// Sent without following a redirect: a 3xx is not the Hub's answer.
	hubResp, err := signedsend.Do(c, hubReq, map[string]string{signedsend.HolderAssertion: hubAssertion})
	if err != nil {
		return nil, fmt.Errorf("POST /route: %w", err)
	}
	defer hubResp.Body.Close()

	respBody, err := readAnswer(hubResp.Body, int64(answerLimit), "the "+txType+" leg carries")
	if err != nil {
		return nil, fmt.Errorf("read /route response: %w", err)
	}
	if hubResp.StatusCode < 200 || hubResp.StatusCode >= 300 {
		return nil, fmt.Errorf("/route returned %d: %s", hubResp.StatusCode, respBody)
	}

	// Decode + verify the response envelope.
	respEnv, err := DecodeEnvelope(respBody)
	if err != nil {
		return nil, fmt.Errorf("decode response envelope: %w", err)
	}
	if respEnv.Metadata.CorrelationID != correlationID {
		return nil, fmt.Errorf("response correlationId %q != request %q", respEnv.Metadata.CorrelationID, correlationID)
	}
	if respEnv.Metadata.Recipient != id.HolderID {
		return nil, fmt.Errorf("response recipient %q != our holderID %q", respEnv.Metadata.Recipient, id.HolderID)
	}
	if !sameLeg(respEnv.Metadata.TransactionType, txType) {
		return nil, fmt.Errorf("response transactionType %q != %q", respEnv.Metadata.TransactionType, txType)
	}
	if respEnv.Metadata.Sender != payer.ID {
		return nil, fmt.Errorf("response sender %q != expected payer %q", respEnv.Metadata.Sender, payer.ID)
	}

	// Verify the response leg's token is bound to this exchange (H1): payer-coverage /
	// respOp, same correlation, holder=payer, subject=pci, payloadHash bound (AI-2).
	var respTok Token
	if err := json.Unmarshal([]byte(respEnv.Metadata.AuthzToken), &respTok); err != nil {
		return nil, fmt.Errorf("unmarshal response authz token: %w", err)
	}
	respHash := sha256.Sum256(respEnv.Ciphertext)
	if err := VerifyBoundWant(
		respTok,
		payer.AuthzPub,
		now,
		"payer-coverage",
		respOp,
		correlationID,
		payer.ID,
		SubjectIs(pci),
		hex.EncodeToString(respHash[:]),
	); err != nil {
		return nil, fmt.Errorf("verify response token: %w", err)
	}

	plaintext, err := Open(respEnv, id.EncPub, id.EncPriv)
	if err != nil {
		return nil, fmt.Errorf("open response envelope: %w", err)
	}
	// Unframe (a frame-capable payer's non-2xx APPLICATION answer surfaces as
	// *AppAnswerError, verbatim) — shared by every runLeg/runLegWithCorr caller.
	// expectedToken = contractToken: the SAME line this leg's request was built
	// (and, when capable, framed) at is what a 2xx framed answer must be stamped
	// with, or leave unstamped (tolerated) — verified by unframeAnswer.
	// The envelope's limit admits a little more than the leg's body limit, so
	// the body is held to its own, an application answer's included: a payer
	// whose system or SDK answers without checking it is refused here, not read.
	bodyLimit := MaxResponseBodyBytesFor(txType)
	tooLarge := &answerTooLargeError{limit: int64(bodyLimit), what: "the " + txType + " leg carries in an answer body"}
	answer, err := unframeAnswer(plaintext, contractToken)
	if err != nil {
		var app *AppAnswerError
		if errors.As(err, &app) && len(app.Body) > bodyLimit {
			return nil, tooLarge
		}
		return nil, err
	}
	if len(answer) > bodyLimit {
		return nil, tooLarge
	}
	return answer, nil
}

// SupplementalReport is the NEW clinical evidence a ClaimUpdate amendment attaches,
// plus its FR-32 provenance facts.
//
// Report is the DiagnosticReport your own system holds, as the JSON it holds: its
// effective date, category, code and content are your system's facts, and the SDK
// carries them as they are. It builds no clinical content of its own and fills in no
// default. Its subject must be the authorization's patient (the resume handle's PatientRef,
// Patient/<member id>): if your system names the patient by its own id, re-point
// subject.reference before you send it.
//
// ProvenanceAgent is REQUIRED: the payer REJECTS supplemental data without
// Provenance. Use the registered holder namespace http://smarthealth.network/ids/holder
// or the NPI namespace http://hl7.org/fhir/sid/us-npi with the actual source
// identifier.
//
// ResumePriorAuth checks both BEFORE sealing and fails with a clear error: the dev
// meets each as a named precondition, not a cryptic three-legs-deep payer rejection.
type SupplementalReport struct {
	Report          []byte               // your system's DiagnosticReport, as JSON — REQUIRED
	ProvenanceAgent ProvenanceIdentifier // FR-32 source identifier — REQUIRED
}

// reportID checks supp.Report is a DiagnosticReport about patientRef and returns its id, which
// may be empty: the bundle builder gives the report its bundle-local id and points the
// Provenance at it. It reads the report and changes nothing in it. The subject is checked
// because the bundle the SDK builds names the authorization's patient: a report about any other
// subject would point at nothing in it.
func (supp SupplementalReport) reportID(patientRef string) (string, error) {
	if len(bytes.TrimSpace(supp.Report)) == 0 {
		return "", fmt.Errorf("SupplementalReport.Report is required: the DiagnosticReport your system holds (the SDK builds none)")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(supp.Report, &fields); err != nil || fields == nil {
		return "", fmt.Errorf("SupplementalReport.Report is not a JSON object")
	}
	var rt, id string
	if err := json.Unmarshal(fields["resourceType"], &rt); err != nil || rt != "DiagnosticReport" {
		return "", fmt.Errorf("SupplementalReport.Report is not a DiagnosticReport (resourceType %s)", strings.TrimSpace(string(fields["resourceType"])))
	}
	if raw, ok := fields["id"]; ok {
		if err := json.Unmarshal(raw, &id); err != nil {
			return "", fmt.Errorf("SupplementalReport.Report's id is not a string: %s", raw)
		}
	}
	var subject struct {
		Reference string `json:"reference"`
	}
	if raw, ok := fields["subject"]; !ok || json.Unmarshal(raw, &subject) != nil || subject.Reference == "" {
		return "", fmt.Errorf("SupplementalReport.Report names no subject.reference; it must be the authorization's patient %q", patientRef)
	}
	if subject.Reference != patientRef {
		return "", fmt.Errorf("SupplementalReport.Report is about %q, not the authorization's patient %q: re-point its subject.reference to %q",
			subject.Reference, patientRef, patientRef)
	}
	return id, nil
}

// ResumePriorAuth drives the exchange-2 ClaimUpdate from a pended PA's resume
// handle: validate supp (complete source identifier, and the caller's own report about the
// authorization's patient → else error, no wire) → build its Provenance →
// BuildConformantClaimUpdateBundleExact (the caller's report carried as it is) (reusing the
// submit QR/SR unchanged, related[] → the original submit correlation, FR-21) → ONE sealed
// round-trip via runLeg under pas-claim-update / pas-update-submit / pas-update-response
// → parse the response. The outcome set is approved | pended | denied: the payer can
// release an INSUFFICIENT amendment back to PENDED (with a still-usable Resume), so
// re-resume is a valid follow-up — not an error. Errors are leg-attributed.
func (id Identity) ResumePriorAuth(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, resume PriorAuthResume, supp SupplementalReport) (PriorAuthResult, error) {
	return id.ResumePriorAuthWith(ctx, c, ep, payer, resume, supp)
}

// ResumePriorAuthWith is ResumePriorAuth with options (see RunPriorAuthWith).
func (id Identity) ResumePriorAuthWith(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, resume PriorAuthResume, supp SupplementalReport, opts ...PriorAuthOption) (PriorAuthResult, error) {
	o, err := priorAuthOptionsOf(opts)
	if err != nil {
		return PriorAuthResult{}, err
	}
	if c == nil {
		c = http.DefaultClient
	}
	res, err := id.resumePriorAuth(ctx, c, ep, payer, resume, supp)
	if err != nil {
		return res, err
	}
	return id.followUp(ctx, c, ep, payer, res, o)
}

func (id Identity) resumePriorAuth(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, resume PriorAuthResume, supp SupplementalReport) (PriorAuthResult, error) {
	// FR-32 precondition: supplemental data MUST carry provenance attribution. Fail loud
	// BEFORE sealing anything rather than letting the payer reject it three legs deep.
	if err := supp.ProvenanceAgent.validate(); err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: SupplementalReport.ProvenanceAgent is required (FR-32: supplemental data must be attributed)")
	}
	// The report is the caller's own, carried as it is: no clinical value is built here.
	reportID, err := supp.reportID(resume.PatientRef)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: %w", err)
	}
	drJSON := supp.Report
	if reportID == "" {
		reportID = conformantPASDRID // the bundle-local id the builder gives it
	}
	provJSON, err := BuildProvenanceWithIdentifier("DiagnosticReport/"+reportID, supp.ProvenanceAgent, id.now())
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: build provenance: %w", err)
	}

	var corrRaw [16]byte
	if _, err := rand.Read(corrRaw[:]); err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: generate update correlation id: %w", err)
	}
	updateCorr := hex.EncodeToString(corrRaw[:])

	// The same payer the submission named, from the same record the handle carries.
	insurer, err := payerOrgFromCoverageSearch(resume.CoverageJSON)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: %w", err)
	}
	// The claim is made under the payer the caller's own Coverage names.
	payerIdentity, err := ParseCoveragePayer(resume.CoverageJSON, nil)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: your Coverage search result names no payer identity: %w", err)
	}
	// The amendment states the submission's own facts and carries the recorded
	// submission's Claim as sent. A handle written before shn-sdk v0.62.0
	// carries neither, and one written by v1.0.0 or earlier records no Claim:
	// each is refused rather than amended with values this package would supply.
	if resume.ClaimFacts == nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: Claim.type, Claim.priority and Claim.item.category %w (expected from the resume handle's claimFacts, which a handle written before shn-sdk v0.62.0 does not carry)", ErrPASClaimFactAbsent)
	}
	if resume.Submission == nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: the prior Claim %w (expected from the resume handle's submission record, which a handle written before shn-sdk v0.62.0 does not carry)", ErrPASClaimFactAbsent)
	}
	bundleJSON, err := BuildConformantClaimUpdateBundleExact(ConformantClaimUpdateInputs{
		PASClaimFacts: *resume.ClaimFacts,
		PriorClaim:    *resume.Submission,
		// The payer's pend the handle kept: the attached report is linked to
		// the items it asks the report for, and to no other.
		Pend:             resume.PendedResponse,
		QR:               resume.QRJSON,
		SR:               resume.SRJSON,
		Provider:         resume.ProviderJSON,
		Coverage:         resume.CoverageJSON,
		Insurer:          insurer,
		PatientRef:       resume.PatientRef,
		CoverageRef:      resume.CoverageRef,
		MemberID:         resume.MemberID,
		MemberIDSystem:   resume.MemberIDSystem,
		Provenance:       provJSON,
		DiagnosticReport: drJSON,
		Corr:             updateCorr,
		OriginalCorr:     resume.OriginalCorrelationID,
		Created:          id.now(),
		// A Da Vinci PAS amended re-POST is not merely "the submit bundle again": the
		// payer has to be able to find the authorization being amended, and to be told
		// that the amendment carries NEW information rather than restating the old.
		// Those are Claim.related[0].claim, which at PAS 2.0 (the line this resume
		// builds at) names the prior by the submission's correlation identifier, the
		// payer looking it up in its own records, and the PAS infoChanged item
		// extension, derived from the recorded submission. Without them a real payer
		// either refuses the update outright or carries the prior decision forward
		// unchanged, so a genuinely-answered amendment comes back still pended — the
		// documented resume flow would never reach a determination. Absolute references
		// make the Bundle's own references resolve against the entries the payer was
		// handed.
		AbsoluteRefs: true,
		Payer:        payerIdentity,
	})
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: build claim update bundle: %w", err)
	}

	// The conformant pas-claim-update leg/op are the only PA-update contract
	// (the minimized pas-claim-update leg + pas-update-submit op have been removed).
	updResp, err := id.runLeg(ctx, c, ep, payer, resume.SubjectPCI,
		"pas-claim-update", "pas-update-submit", "pas-update-response", bundleJSON)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: %w", err)
	}
	result, err := parsePASOutcome(updResp)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-update-submit: parse update response: %w", err)
	}
	if result.Outcome == "pended" {
		// The payer re-pended the amendment. Carry a still-usable Resume (same
		// original correlation + the same QR/SR) so the dev can re-resume, with
		// the continuation facts of the amendment the payer is now holding.
		var cont *PriorAuthContinuation
		if resume.Continuation != nil {
			next, err := NewPriorAuthContinuation(resume.Continuation.Line, resume.Continuation.PayerHolder,
				resume.Continuation.MemberID, bundleJSON, updResp)
			if err != nil {
				return PriorAuthResult{}, fmt.Errorf("pas-update-submit: record continuation: %w", err)
			}
			cont = &next
		} else if resume.MemberID != "" {
			next, err := NewPriorAuthContinuation(LineOf(ContractPAPAS20), payer.ID, resume.MemberID, bundleJSON, updResp)
			if err != nil {
				return PriorAuthResult{}, fmt.Errorf("pas-update-submit: record continuation: %w", err)
			}
			cont = &next
		}
		// The handle is the original submission's, copied whole so no fact of it is
		// lost: only what the payer now holds, still needs and last answered changes.
		handle := resume
		handle.Continuation = cont
		handle.NeededItems = result.NeededItems
		handle.PendedResponse = json.RawMessage(updResp)
		result.Resume = &handle
	}
	return result, nil
}

// MaxPriorAuthWait and MaxPriorAuthInquiries bound a follow-up wait: a wait
// longer than MaxPriorAuthWait is shortened to it, and at most
// MaxPriorAuthInquiries inquiries are sent per wait (PAS 2.2.1 asks clients to
// avoid repeated inquiries; each is an audited exchange).
//
// MaxPriorAuthWait is what the schedule below can actually deliver: its sixth
// and last inquiry falls due 26 s after the pend, so a longer bound would hold
// your call open with no inquiry left to make. A decision that is hours away is
// not a longer wait — keep the resume handle and inquire again later.
const (
	MaxPriorAuthWait      = 30 * time.Second
	MaxPriorAuthInquiries = 6
)

// Inquiry schedule: the first inquiry runs 2 s after the pend, later ones
// back off exponentially, capped at 5 s. The delays before the six inquiries
// are 2, 4, 5, 5, 5, 5 seconds, so the last falls due at 26 s — the reach
// MaxPriorAuthWait is set from, and TestPriorAuthWait_TheBoundIsReachable
// holds the two together.
const (
	priorAuthFirstInquiry   = 2 * time.Second
	priorAuthInquiryBackoff = 5 * time.Second
)

// priorAuthScheduleReach is the instant the last inquiry a wait may make falls
// due, measured from the pend: the sum of the delays before each of the
// MaxPriorAuthInquiries inquiries.
func priorAuthScheduleReach() time.Duration {
	total, delay := time.Duration(0), priorAuthFirstInquiry
	for i := 0; i < MaxPriorAuthInquiries; i++ {
		total += delay
		delay = min(2*delay, priorAuthInquiryBackoff)
	}
	return total
}

// PriorAuthOption configures RunPriorAuthWith and ResumePriorAuthWith.
type PriorAuthOption func(*priorAuthOptions)

type priorAuthOptions struct {
	wait    time.Duration
	records *PASInquiryRecords
	timer   waitTimer
}

// WithWait follows a pended decision up with inquiries for up to d (0, the
// default, does not wait; a longer wait is shortened to MaxPriorAuthWait).
// It needs WithInquiryRecords. Waiting requires a payer gateway that serves
// inquiries (Smart Gateway v0.45.0 or later). Cancellation follows the
// context.
func WithWait(d time.Duration) PriorAuthOption {
	return func(o *priorAuthOptions) { o.wait = d }
}

// WithInquiryRecords supplies the records an inquiry embeds (see
// Identity.Inquire).
func WithInquiryRecords(r PASInquiryRecords) PriorAuthOption {
	return func(o *priorAuthOptions) { o.records = &r }
}

// withWaitTimer replaces the wait's clock and sleep (tests).
func withWaitTimer(t waitTimer) PriorAuthOption {
	return func(o *priorAuthOptions) { o.timer = t }
}

func priorAuthOptionsOf(opts []PriorAuthOption) (priorAuthOptions, error) {
	var o priorAuthOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	switch {
	case o.wait < 0:
		return o, fmt.Errorf("shnsdk: WithWait(%s) is negative", o.wait)
	case o.wait > MaxPriorAuthWait:
		o.wait = MaxPriorAuthWait
	}
	if o.wait > 0 && o.records == nil {
		return o, errors.New("shnsdk: WithWait needs WithInquiryRecords (an inquiry embeds your Patient, Coverage, provider and payer records)")
	}
	return o, nil
}

// waitTimer is the wait's clock and sleep.
type waitTimer interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realWaitTimer struct{ id Identity }

func (t realWaitTimer) Now() time.Time { return t.id.now() }

func (realWaitTimer) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// followUp runs the wait: while the decision is pended and the wait allows,
// inquire on the schedule above.
func (id Identity) followUp(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, res PriorAuthResult, o priorAuthOptions) (PriorAuthResult, error) {
	if o.wait <= 0 || res.Outcome != "pended" || res.Resume == nil {
		return res, nil
	}
	timer := o.timer
	if timer == nil {
		timer = realWaitTimer{id: id}
	}
	deadline := timer.Now().Add(o.wait)
	delay := priorAuthFirstInquiry
	for n := 0; n < MaxPriorAuthInquiries; n++ {
		if timer.Now().Add(delay).After(deadline) {
			break
		}
		if err := timer.Sleep(ctx, delay); err != nil {
			return res, fmt.Errorf("pas-inquire: wait: %w", err)
		}
		next, err := id.Inquire(ctx, c, ep, payer, *res.Resume, *o.records)
		if err != nil {
			return res, err
		}
		res = next
		if res.Outcome != "pended" {
			return res, nil
		}
		delay = min(2*delay, priorAuthInquiryBackoff)
	}
	return res, nil
}

// Inquiry errors.
var (
	// ErrNoContinuation: the resume handle carries no continuation facts (it
	// was written by an SDK without inquiry support).
	ErrNoContinuation = errors.New("shnsdk: the resume handle has no continuation facts")
	// ErrInquiryNoMatch: no ClaimResponse in the payer's answer is about the
	// request asked about.
	ErrInquiryNoMatch = errors.New("shnsdk: the inquiry answer holds no decision about this request")
	// ErrInquiryAmbiguous: more than one ClaimResponse in the payer's answer
	// is about the request asked about.
	ErrInquiryAmbiguous = errors.New("shnsdk: the inquiry answer holds more than one decision about this request")
)

// PASInquiryIdentifierSystem is the identifier system of the inquiry
// identifiers Inquire mints.
const PASInquiryIdentifierSystem = "urn:shn:pas:inquiry"

// Inquire asks the payer for its current decision on a pended prior
// authorization (Da Vinci PAS Claim/$inquire, transaction type
// pas-claim-inquire). The inquiry is built from the handle's continuation
// facts and your records (BuildPASInquiryBundle at the handle's line), with a
// fresh inquiry identifier, and sent to the payer the handle names. The
// payer's answer is matched to the request by item trace number (or the
// payer's own identifiers); no match or more than one is an error
// (ErrInquiryNoMatch, ErrInquiryAmbiguous). The result is the payer's
// decision: approved, denied, or pended with an updated Resume.
//
// The inquiry leg is served by Smart Gateway v0.45.0 and later; an older
// payer gateway refuses it.
func (id Identity) Inquire(ctx context.Context, c *http.Client, ep Endpoints, payer Payer, resume PriorAuthResume, records PASInquiryRecords) (PriorAuthResult, error) {
	if c == nil {
		c = http.DefaultClient
	}
	cont := resume.Continuation
	if cont == nil {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: %w", ErrNoContinuation)
	}
	if cont.PayerHolder != payer.ID {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: the handle is for payer %q, not %q", cont.PayerHolder, payer.ID)
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: generate inquiry id: %w", err)
	}
	inquiryID := hex.EncodeToString(raw[:])
	inq, err := BuildPASInquiryBundle(cont.Line, cont.InquiryInputs("inquiry-"+inquiryID,
		PASIdentifier{System: PASInquiryIdentifierSystem, Value: inquiryID}, records, id.now()))
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: %w", err)
	}
	answer, err := id.runLeg(ctx, c, ep, payer, resume.SubjectPCI,
		"pas-claim-inquire", "pas-inquire", "pas-inquire-response", inq.Body)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: %w", err)
	}
	result, err := inquiryDecision(answer, *cont)
	if err != nil {
		return PriorAuthResult{}, fmt.Errorf("pas-inquire: %w", err)
	}
	if result.Outcome == "pended" {
		next := *cont
		next.Items = slices.Clone(cont.Items)
		next.ClaimResponseIdentifiers = slices.Clone(cont.ClaimResponseIdentifiers)
		if err := next.Record(answer); err != nil {
			return PriorAuthResult{}, fmt.Errorf("pas-inquire: %w", err)
		}
		handle := resume
		handle.Continuation = &next
		handle.NeededItems = result.NeededItems
		result.Resume = &handle
	}
	return result, nil
}

// InquiryDecision reads a payer's `Claim/$inquire` answer for ONE request: the
// ClaimResponse the continuation's own facts match — an item trace number it
// sent, an identifier the payer answered it with, or its authorization
// reference — and the determination that response carries.
//
// It is the requester's half of the inquiry, and it is exported so that a
// requester driving the leg itself (a gateway running a participant's own
// workflow, rather than this client's Inquire) matches an answer the SAME way.
// Two readings of "which decision is mine" would differ the first time a payer
// answered with several.
//
// An answer holding no matching response is ErrInquiryNoMatch, and one holding
// several is ErrInquiryAmbiguous. Neither is resolved by taking the first: an
// inquiry that matched nothing has not been answered, and one that matched twice
// has not been answered unambiguously.
func InquiryDecision(answer []byte, cont PriorAuthContinuation) (PriorAuthResult, error) {
	return inquiryDecision(answer, cont)
}

// inquiryDecision finds the one ClaimResponse in an inquiry answer that is
// about the continuation's request and classifies it. The answer is a Bundle
// (PAS 2.0.1, 2.1.0) or a Parameters holding Bundles (2.2.1).
func inquiryDecision(answer []byte, cont PriorAuthContinuation) (PriorAuthResult, error) {
	var head struct {
		ResourceType string `json:"resourceType"`
		Parameter    []struct {
			Resource json.RawMessage `json:"resource"`
		} `json:"parameter"`
	}
	if err := json.Unmarshal(answer, &head); err != nil {
		return PriorAuthResult{}, fmt.Errorf("parse inquiry answer: %w", err)
	}
	var bundles []json.RawMessage
	switch head.ResourceType {
	case "Bundle":
		bundles = []json.RawMessage{answer}
	case "Parameters":
		for _, p := range head.Parameter {
			if len(p.Resource) > 0 {
				bundles = append(bundles, p.Resource)
			}
		}
	default:
		return PriorAuthResult{}, fmt.Errorf("inquiry answer is a %q, not a Bundle or Parameters", head.ResourceType)
	}
	var matchBundle, matchResponse json.RawMessage
	var responsesInBundle, matches int
	for _, b := range bundles {
		responses, err := claimResponsesIn(b)
		if err != nil {
			return PriorAuthResult{}, fmt.Errorf("parse inquiry answer: %w", err)
		}
		for _, cr := range responses {
			if cont.matches(cr) {
				matches++
				matchBundle, matchResponse, responsesInBundle = b, cr, len(responses)
			}
		}
	}
	switch {
	case matches == 0:
		return PriorAuthResult{}, ErrInquiryNoMatch
	case matches > 1:
		return PriorAuthResult{}, ErrInquiryAmbiguous
	case responsesInBundle == 1:
		// The Bundle holds only this decision: its Tasks are this decision's.
		return parsePASOutcome(matchBundle)
	default:
		return parsePASOutcome(matchResponse)
	}
}

// collectionEntryFullURL is the fullUrl of entry i of a collection Bundle the
// SDK writes, which seed names: an absolute urn:uuid, as FHIR R4 requires of a
// Bundle entry, holding a name-based (version 5) UUID, so the same seed and
// entry give the same fullUrl. A payer resolves a context reference by the
// resource's own Type/id. It never equals the resource's own id: a fullUrl of
// urn:uuid:<the resource's id> makes a HAPI-based payer replace the
// resource's id with the fullUrl when it parses the Bundle.
func collectionEntryFullURL(seed string, i int, resourceID string) string {
	name := seed + "/" + strconv.Itoa(i)
	for {
		u := nameBasedUUID(name)
		if u != resourceID {
			return "urn:uuid:" + u
		}
		name += "/"
	}
}

// uuidNamespaceURL is RFC 4122's name space for URLs.
var uuidNamespaceURL = [16]byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}

// nameBasedUUID is the RFC 4122 version 5 UUID of name in uuidNamespaceURL,
// in its lowercase string form.
func nameBasedUUID(name string) string {
	h := sha1.New()
	h.Write(uuidNamespaceURL[:])
	h.Write([]byte(name))
	sum := h.Sum(nil)
	sum[6] = sum[6]&0x0f | 0x50
	sum[8] = sum[8]&0x3f | 0x80
	x := hex.EncodeToString(sum[:16])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}
