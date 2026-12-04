package shnsdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/samply/golang-fhir-models/fhir-models/fhir"
)

func dtrOperationsBase(t *testing.T) []byte {
	t.Helper()
	b, err := BuildProviderIngressCapabilityStatement(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), SupportedContractVersions())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type dtrStatedOperation struct {
	Name          string `json:"name"`
	Definition    string `json:"definition"`
	Documentation string `json:"documentation"`
}

// statedOperations reads each resource type's operations off the server rest.
func statedOperations(t *testing.T, stmt []byte) (map[string][]dtrStatedOperation, []string) {
	t.Helper()
	var cs struct {
		Rest []struct {
			Mode     string `json:"mode"`
			Resource []struct {
				Type      string               `json:"type"`
				Operation []dtrStatedOperation `json:"operation"`
			} `json:"resource"`
		} `json:"rest"`
	}
	if err := json.Unmarshal(stmt, &cs); err != nil || len(cs.Rest) != 1 || cs.Rest[0].Mode != "server" {
		t.Fatalf("statement %s: %v", stmt, err)
	}
	ops := map[string][]dtrStatedOperation{}
	var order []string
	for _, r := range cs.Rest[0].Resource {
		ops[r.Type] = r.Operation
		order = append(order, r.Type)
	}
	return ops, order
}

// The provider ingress statement on its own states neither call, so a gateway
// that pins shn-sdk v1.20.0 states nothing new until it serves them.
func TestBuildProviderIngressCapabilityStatement_StatesNoDTRExpandOrErrorLog(t *testing.T) {
	stmt := dtrOperationsBase(t)
	ops, _ := statedOperations(t, stmt)
	if _, ok := ops["ValueSet"]; ok {
		t.Fatal("the statement declares ValueSet")
	}
	for _, op := range ops["Questionnaire"] {
		if op.Name == "log-questionnaire-errors" {
			t.Fatal("the statement states $log-questionnaire-errors")
		}
	}
	if bytes.Contains(stmt, []byte(valueSetExpandOp)) || bytes.Contains(stmt, []byte(dtrLogQuestionnaireErrorsOp)) {
		t.Fatal("the statement names either definition")
	}
}

// WithDTRExpandAndErrorLog states $log-questionnaire-errors on the
// Questionnaire entry, after its own operations, and a ValueSet entry stating
// $expand, after every resource, each with its definition and its routing
// documentation; everything else is the statement as built, byte for byte.
func TestWithDTRExpandAndErrorLog_AddsTheOperations(t *testing.T) {
	stmt := dtrOperationsBase(t)
	in := bytes.Clone(stmt)
	out, err := WithDTRExpandAndErrorLog(stmt)
	if err != nil {
		t.Fatalf("WithDTRExpandAndErrorLog: %v", err)
	}
	if !bytes.Equal(stmt, in) {
		t.Fatal("WithDTRExpandAndErrorLog changed its input")
	}
	if again, err := WithDTRExpandAndErrorLog(stmt); err != nil || !bytes.Equal(out, again) {
		t.Fatal("WithDTRExpandAndErrorLog is not deterministic")
	}
	if _, err := fhir.UnmarshalCapabilityStatement(out); err != nil {
		t.Fatalf("the output is not a CapabilityStatement: %v", err)
	}

	before, beforeOrder := statedOperations(t, stmt)
	after, afterOrder := statedOperations(t, out)
	if want := append(append([]string(nil), beforeOrder...), "ValueSet"); strings.Join(afterOrder, ",") != strings.Join(want, ",") {
		t.Fatalf("resources %v, want %v", afterOrder, want)
	}
	q := after["Questionnaire"]
	if len(q) != len(before["Questionnaire"])+1 {
		t.Fatalf("Questionnaire operations %+v, want the statement's and one more", q)
	}
	for i, op := range before["Questionnaire"] {
		if q[i] != op {
			t.Fatalf("Questionnaire operation %d is %+v, was %+v", i, q[i], op)
		}
	}
	logErrors := q[len(q)-1]
	if logErrors.Name != "log-questionnaire-errors" || logErrors.Definition != "http://hl7.org/fhir/us/davinci-dtr/OperationDefinition/log-questionnaire-errors" {
		t.Fatalf("the added Questionnaire operation is %+v", logErrors)
	}
	vs := after["ValueSet"]
	if len(vs) != 1 || vs[0].Name != "expand" || vs[0].Definition != "http://hl7.org/fhir/OperationDefinition/ValueSet-expand" {
		t.Fatalf("the ValueSet entry's operations are %+v", vs)
	}
	for _, op := range []dtrStatedOperation{logErrors, vs[0]} {
		for _, says := range []string{"issued", "refused when", "no one such payer", "relayed exactly"} {
			if !strings.Contains(op.Documentation, says) {
				t.Errorf("%s's documentation does not say %q: %s", op.Name, says, op.Documentation)
			}
		}
	}
	if !strings.Contains(logErrors.Documentation, "PHI") {
		t.Errorf("$log-questionnaire-errors' documentation does not name the participant's PHI obligation: %s", logErrors.Documentation)
	}
	for name, ops := range before {
		if name == "Questionnaire" {
			continue
		}
		if a, b := mustJSON(t, after[name]), mustJSON(t, ops); a != b {
			t.Fatalf("%s's operations changed: %s, were %s", name, a, b)
		}
	}

	// Taking the additions out leaves the statement as built.
	logEntry := mustJSON(t, logErrors)
	vsEntry := `{"type":"ValueSet","operation":[` + mustJSON(t, vs[0]) + `]}`
	cut := bytes.Replace(out, []byte(","+logEntry), nil, 1)
	cut = bytes.Replace(cut, []byte(","+vsEntry+"]"), []byte("]"), 1)
	if !bytes.Equal(cut, stmt) {
		t.Fatalf("around the additions, the output\n%s\nis not the statement\n%s", cut, stmt)
	}
}

// Composed with WithSubscription, in either order, each keeps the other's
// addition.
func TestWithDTRExpandAndErrorLog_ComposesWithSubscription(t *testing.T) {
	stmt := dtrOperationsBase(t)
	sub := SubscriptionCapability{SearchParams: subscribeSearchParams, StatusOperation: true}
	a, err := WithSubscription(stmt, sub)
	if err != nil {
		t.Fatal(err)
	}
	if a, err = WithDTRExpandAndErrorLog(a); err != nil {
		t.Fatal(err)
	}
	b, err := WithDTRExpandAndErrorLog(stmt)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = WithSubscription(b, sub); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string][]byte{"Subscription first": a, "DTR first": b} {
		ops, order := statedOperations(t, out)
		if !strings.Contains(strings.Join(order, ","), "Subscription") {
			t.Errorf("%s: resources %v, want Subscription kept", name, order)
		}
		if vs := ops["ValueSet"]; len(vs) != 1 || vs[0].Name != "expand" {
			t.Errorf("%s: ValueSet operations %+v, want $expand", name, vs)
		}
		if q := ops["Questionnaire"]; len(q) == 0 || q[len(q)-1].Name != "log-questionnaire-errors" {
			t.Errorf("%s: Questionnaire operations %+v, want $log-questionnaire-errors last", name, q)
		}
	}
}

// A statement that already declares ValueSet gains $expand after that
// entry's own operations, its one ValueSet entry kept, and a client rest
// beside the server rest is kept.
func TestWithDTRExpandAndErrorLog_AddsToAValueSetEntryAndKeepsAClientRest(t *testing.T) {
	cs, err := fhir.UnmarshalCapabilityStatement(dtrOperationsBase(t))
	if err != nil {
		t.Fatal(err)
	}
	def := "http://example.org/OperationDefinition/x"
	cs.Rest[0].Resource = append(cs.Rest[0].Resource, fhir.CapabilityStatementRestResource{
		Type:      fhir.ResourceTypeValueSet,
		Operation: []fhir.CapabilityStatementRestResourceOperation{{Name: "x", Definition: def}},
	})
	client := cs.Rest[0]
	client.Mode = fhir.RestfulCapabilityModeClient
	client.Resource = nil
	cs.Rest = append(cs.Rest, client)
	stmt, err := json.Marshal(cs)
	if err != nil {
		t.Fatal(err)
	}
	out, err := WithDTRExpandAndErrorLog(stmt)
	if err != nil {
		t.Fatalf("WithDTRExpandAndErrorLog: %v", err)
	}
	got, err := fhir.UnmarshalCapabilityStatement(out)
	if err != nil || len(got.Rest) != 2 || got.Rest[1].Mode != fhir.RestfulCapabilityModeClient {
		t.Fatalf("rests %+v: %v", got.Rest, err)
	}
	var valueSets int
	for _, r := range got.Rest[0].Resource {
		if r.Type != fhir.ResourceTypeValueSet {
			continue
		}
		valueSets++
		if len(r.Operation) != 2 || r.Operation[0].Name != "x" || r.Operation[1].Name != "expand" || r.Operation[1].Definition != valueSetExpandOp {
			t.Fatalf("the ValueSet entry's operations are %+v, want its own then $expand", r.Operation)
		}
	}
	if valueSets != 1 {
		t.Fatalf("%d ValueSet entries, want the statement's one", valueSets)
	}
}

// Every statement WithDTRExpandAndErrorLog cannot honestly add to is refused,
// as ErrDTRExpandAndErrorLog: the rejection rows.
func TestWithDTRExpandAndErrorLog_Refuses(t *testing.T) {
	stmt := dtrOperationsBase(t)
	stated, err := WithDTRExpandAndErrorLog(stmt)
	if err != nil {
		t.Fatal(err)
	}
	base, err := fhir.UnmarshalCapabilityStatement(stmt)
	if err != nil {
		t.Fatal(err)
	}
	mustMarshal := func(cs fhir.CapabilityStatement) []byte {
		b, err := json.Marshal(cs)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Each variant shares nothing it changes with base.
	variant := func(edit func(rest *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest) []byte {
		cs := base
		rest := base.Rest[0]
		rest.Resource = append([]fhir.CapabilityStatementRestResource(nil), base.Rest[0].Resource...)
		rest.Operation = append([]fhir.CapabilityStatementRestResourceOperation(nil), base.Rest[0].Operation...)
		for i := range rest.Resource {
			rest.Resource[i].Operation = append([]fhir.CapabilityStatementRestResourceOperation(nil), rest.Resource[i].Operation...)
		}
		cs.Rest = edit(&rest)
		return mustMarshal(cs)
	}
	questionnaireAt := func(rest *fhir.CapabilityStatementRest) int {
		for i, r := range rest.Resource {
			if r.Type == fhir.ResourceTypeQuestionnaire {
				return i
			}
		}
		t.Fatal("the statement declares no Questionnaire")
		return -1
	}
	const (
		notCS      = "not a CapabilityStatement"
		unreadable = "cannot be read"
		notAsGiven = "would not write back as given"
		noServer   = "has no rest of mode server"
		twoServer  = "more than one rest of mode server"
		noQ        = "declares no Questionnaire"
		twoQ       = "declares Questionnaire more than once"
		twoVS      = "declares ValueSet more than once"
		hasLog     = "already states $log-questionnaire-errors"
		hasExpand  = "already states $expand"
		atRest     = "rest level states"
	)
	for name, row := range map[string]struct {
		stmt []byte
		why  string
	}{
		"not JSON":                            {[]byte("<CapabilityStatement/>"), notCS},
		"empty":                               {nil, notCS},
		"another resource":                    {[]byte(`{"resourceType":"Bundle","type":"searchset"}`), notCS},
		"resourceType in another case":        {bytes.Replace(stmt, []byte(`"resourceType":"CapabilityStatement"`), []byte(`"resourceType":"capabilitystatement"`), 1), notCS},
		"an unknown resource type":            {bytes.Replace(stmt, []byte(`"type":"Claim"`), []byte(`"type":"Clam"`), 1), unreadable},
		"a member no CapabilityStatement has": {bytes.Replace(stmt, []byte(`{"status"`), []byte(`{"x-vendor":1,"status"`), 1), notAsGiven},
		"written another way":                 {append(bytes.Clone(stmt), '\n'), notAsGiven},
		"no rest": {variant(func(*fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			return nil
		}), noServer},
		"only a client rest": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Mode = fhir.RestfulCapabilityModeClient
			return []fhir.CapabilityStatementRest{*r}
		}), noServer},
		"two server rests": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			return []fhir.CapabilityStatementRest{*r, *r}
		}), twoServer},
		"no Questionnaire": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			i := questionnaireAt(r)
			r.Resource = append(r.Resource[:i], r.Resource[i+1:]...)
			return []fhir.CapabilityStatementRest{*r}
		}), noQ},
		"two Questionnaire entries": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Resource = append(r.Resource, r.Resource[questionnaireAt(r)])
			return []fhir.CapabilityStatementRest{*r}
		}), twoQ},
		"already stated": {stated, hasLog},
		"$log-questionnaire-errors by name": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			i := questionnaireAt(r)
			r.Resource[i].Operation = append(r.Resource[i].Operation, fhir.CapabilityStatementRestResourceOperation{Name: "log-questionnaire-errors", Definition: "http://example.org/OperationDefinition/x"})
			return []fhir.CapabilityStatementRest{*r}
		}), hasLog},
		"$log-questionnaire-errors by definition": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			i := questionnaireAt(r)
			r.Resource[i].Operation = append(r.Resource[i].Operation, fhir.CapabilityStatementRestResourceOperation{Name: "log-errors", Definition: dtrLogQuestionnaireErrorsOp})
			return []fhir.CapabilityStatementRest{*r}
		}), hasLog},
		"$log-questionnaire-errors by a name with its $": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			i := questionnaireAt(r)
			r.Resource[i].Operation = append(r.Resource[i].Operation, fhir.CapabilityStatementRestResourceOperation{Name: "$log-questionnaire-errors", Definition: "http://example.org/OperationDefinition/x"})
			return []fhir.CapabilityStatementRest{*r}
		}), hasLog},
		"$log-questionnaire-errors by a versioned definition": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			i := questionnaireAt(r)
			r.Resource[i].Operation = append(r.Resource[i].Operation, fhir.CapabilityStatementRestResourceOperation{Name: "log-errors", Definition: dtrLogQuestionnaireErrorsOp + "|2.2.0"})
			return []fhir.CapabilityStatementRest{*r}
		}), hasLog},
		"$expand on a ValueSet entry": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Resource = append(r.Resource, fhir.CapabilityStatementRestResource{Type: fhir.ResourceTypeValueSet,
				Operation: []fhir.CapabilityStatementRestResourceOperation{{Name: "expand", Definition: valueSetExpandOp}}})
			return []fhir.CapabilityStatementRest{*r}
		}), hasExpand},
		"$expand by a versioned definition": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Resource = append(r.Resource, fhir.CapabilityStatementRestResource{Type: fhir.ResourceTypeValueSet,
				Operation: []fhir.CapabilityStatementRestResourceOperation{{Name: "x", Definition: valueSetExpandOp + "|4.0.1"}}})
			return []fhir.CapabilityStatementRest{*r}
		}), hasExpand},
		"two ValueSet entries": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Resource = append(r.Resource, fhir.CapabilityStatementRestResource{Type: fhir.ResourceTypeValueSet}, fhir.CapabilityStatementRestResource{Type: fhir.ResourceTypeValueSet})
			return []fhir.CapabilityStatementRest{*r}
		}), twoVS},
		"$expand at the rest level": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Operation = append(r.Operation, fhir.CapabilityStatementRestResourceOperation{Name: "expand", Definition: valueSetExpandOp})
			return []fhir.CapabilityStatementRest{*r}
		}), atRest},
		"$log-questionnaire-errors at the rest level": {variant(func(r *fhir.CapabilityStatementRest) []fhir.CapabilityStatementRest {
			r.Operation = append(r.Operation, fhir.CapabilityStatementRestResourceOperation{Name: "log-questionnaire-errors", Definition: dtrLogQuestionnaireErrorsOp})
			return []fhir.CapabilityStatementRest{*r}
		}), atRest},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := WithDTRExpandAndErrorLog(row.stmt)
			if !errors.Is(err, ErrDTRExpandAndErrorLog) || !strings.Contains(err.Error(), row.why) || out != nil {
				t.Fatalf("got %s, %v; want ErrDTRExpandAndErrorLog saying %q", out, err, row.why)
			}
		})
	}
	// The base statement itself is not refused: every row above is one change.
	if _, err := WithDTRExpandAndErrorLog(stmt); err != nil {
		t.Fatal(err)
	}
}
