package shnsdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/samply/golang-fhir-models/fhir-models/fhir"
)

// The definitions WithDTRExpandAndErrorLog states. $expand is FHIR R4's own
// ValueSet operation, the definition a DTR payer's CapabilityStatement cites
// at DTR 2.0.1, 2.1.0 and 2.2.0 (2.2.0's DTR-ValueSet-expand is based on it).
// $log-questionnaire-errors keeps one canonical at every DTR line.
const (
	valueSetExpandOp            = "http://hl7.org/fhir/OperationDefinition/ValueSet-expand"
	dtrLogQuestionnaireErrorsOp = "http://hl7.org/fhir/us/davinci-dtr/OperationDefinition/log-questionnaire-errors"
)

// ErrDTRExpandAndErrorLog is a statement WithDTRExpandAndErrorLog does not
// add to.
var ErrDTRExpandAndErrorLog = errors.New("shnsdk: cannot declare the ValueSet $expand and DTR $log-questionnaire-errors operations")

// WithDTRExpandAndErrorLog returns stmt, a provider ingress statement, with
// the two operations a DTR client calls at its one payer endpoint beside the
// questionnaire package and its rounds: $log-questionnaire-errors (type
// level, the DTR OperationDefinition) after its Questionnaire entry's
// operations, and $expand (type level, FHIR R4's ValueSet-expand) after its
// ValueSet entry's, the entry added after the resources stmt declares when it
// has none. Each operation's documentation says whose system the call
// reaches. Everything else in stmt is kept as it is, and the output is
// marshalled as the statement builders marshal theirs, so a statement from
// BuildProviderIngressCapabilityStatement is kept byte for byte around the
// additions. A gateway states them only from the release that serves them;
// BuildProviderIngressCapabilityStatement alone states neither.
//
// It refuses, as ErrDTRExpandAndErrorLog, a statement that is not a
// CapabilityStatement, that this library would not marshal back byte for byte
// (so nothing in it would be lost), that has no rest of mode server or more
// than one, that has no Questionnaire entry there or more than one, or more
// than one ValueSet entry, or that already states either operation: by its
// name, with or without a "$", or by its definition with or without a
// version, on its resource's entry or at the rest level.
func WithDTRExpandAndErrorLog(stmt []byte) ([]byte, error) {
	var head struct {
		ResourceType string `json:"resourceType"`
	}
	if err := json.Unmarshal(stmt, &head); err != nil || head.ResourceType != "CapabilityStatement" {
		return nil, fmt.Errorf("%w: not a CapabilityStatement", ErrDTRExpandAndErrorLog)
	}
	cs, err := fhir.UnmarshalCapabilityStatement(stmt)
	if err != nil {
		return nil, fmt.Errorf("%w: the statement cannot be read: %v", ErrDTRExpandAndErrorLog, err)
	}
	if again, err := json.Marshal(cs); err != nil || !bytes.Equal(again, stmt) {
		return nil, fmt.Errorf("%w: the statement holds what this library would not write back as given", ErrDTRExpandAndErrorLog)
	}
	server := -1
	for i, rest := range cs.Rest {
		if rest.Mode != fhir.RestfulCapabilityModeServer {
			continue
		}
		if server >= 0 {
			return nil, fmt.Errorf("%w: the statement has more than one rest of mode server", ErrDTRExpandAndErrorLog)
		}
		server = i
	}
	if server < 0 {
		return nil, fmt.Errorf("%w: the statement has no rest of mode server", ErrDTRExpandAndErrorLog)
	}
	rest := &cs.Rest[server]
	if stated(rest.Operation, "log-questionnaire-errors", dtrLogQuestionnaireErrorsOp) || stated(rest.Operation, "expand", valueSetExpandOp) {
		return nil, fmt.Errorf("%w: the statement's rest level states $log-questionnaire-errors or $expand", ErrDTRExpandAndErrorLog)
	}
	questionnaire, valueSet := -1, -1
	for i, r := range rest.Resource {
		switch r.Type {
		case fhir.ResourceTypeQuestionnaire:
			if questionnaire >= 0 {
				return nil, fmt.Errorf("%w: the statement declares Questionnaire more than once", ErrDTRExpandAndErrorLog)
			}
			questionnaire = i
		case fhir.ResourceTypeValueSet:
			if valueSet >= 0 {
				return nil, fmt.Errorf("%w: the statement declares ValueSet more than once", ErrDTRExpandAndErrorLog)
			}
			valueSet = i
		}
	}
	if questionnaire < 0 {
		return nil, fmt.Errorf("%w: the statement declares no Questionnaire", ErrDTRExpandAndErrorLog)
	}
	if stated(rest.Resource[questionnaire].Operation, "log-questionnaire-errors", dtrLogQuestionnaireErrorsOp) {
		return nil, fmt.Errorf("%w: the statement already states $log-questionnaire-errors", ErrDTRExpandAndErrorLog)
	}
	if valueSet >= 0 && stated(rest.Resource[valueSet].Operation, "expand", valueSetExpandOp) {
		return nil, fmt.Errorf("%w: the statement already states $expand", ErrDTRExpandAndErrorLog)
	}
	logErrorsDoc := "A DTR client's report of the errors it met in a payer's Questionnaire. It reaches the payer whose questionnaire package, carried by this gateway, issued the Questionnaire the report names, and is refused when the report names no one such payer. The network reads only what the report names, to route it; the report itself must hold no PHI. The payer's answer is relayed exactly."
	expandDoc := "A value set's expansion. It reaches the payer whose questionnaire package, carried by this gateway, issued the ValueSet the call names, and is refused when the call names no one such payer. The payer's answer is relayed exactly."
	// R4 names an operation here without its "$".
	rest.Resource[questionnaire].Operation = append(rest.Resource[questionnaire].Operation,
		fhir.CapabilityStatementRestResourceOperation{Name: "log-questionnaire-errors", Definition: dtrLogQuestionnaireErrorsOp, Documentation: &logErrorsDoc})
	expand := fhir.CapabilityStatementRestResourceOperation{Name: "expand", Definition: valueSetExpandOp, Documentation: &expandDoc}
	if valueSet >= 0 {
		rest.Resource[valueSet].Operation = append(rest.Resource[valueSet].Operation, expand)
	} else {
		rest.Resource = append(rest.Resource, fhir.CapabilityStatementRestResource{
			Type:      fhir.ResourceTypeValueSet,
			Operation: []fhir.CapabilityStatementRestResourceOperation{expand},
		})
	}
	return json.Marshal(cs) // fhir.CapabilityStatement.MarshalJSON injects resourceType
}

// stated reports whether ops names the operation called name, with or
// without the "$" R4 leaves out, or one whose definition is canonical, with
// or without a version.
func stated(ops []fhir.CapabilityStatementRestResourceOperation, name, canonical string) bool {
	for _, op := range ops {
		def, _, _ := strings.Cut(op.Definition, "|")
		if strings.TrimPrefix(op.Name, "$") == name || def == canonical {
			return true
		}
	}
	return false
}
