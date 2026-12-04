package shnsdk

import (
	"math"
	"strings"
)

// MaxAttachmentBytes is the network's ceiling on the body of one
// documentation attachment submission (the cdex-attachment-submit leg, CDex
// $submit-attachment): no gateway's setting for the leg may be above it. It
// is the bound the gateways' strict JSON scan reads a body to.
const MaxAttachmentBytes = 16 << 20 // 16 MiB

// MaxAttachmentRequestBytes caps the sealed envelope that carries an
// attachment submission: a body at MaxAttachmentBytes, with its request frame
// and seal, base64 in the envelope (about 4/3 of it), plus room for the
// envelope's metadata.
const MaxAttachmentRequestBytes = 22 << 20 // 22 MiB

// requestCaps are the legs whose request envelope has a cap of its own, by
// the leg's flat transaction type; every other leg's is MaxRequestBytes.
var requestCaps = map[string]int{
	"cdex-attachment-submit": MaxAttachmentRequestBytes,
}

// MaxRequestBytesFor returns the request envelope cap of the leg named by
// txType, in either form of its name: its own cap when it has one, and
// MaxRequestBytes for every other leg and for a name no leg has.
func MaxRequestBytesFor(txType string) int {
	if flat, ok := FlatTransactionType(txType); ok {
		if n, ok := requestCaps[flat]; ok {
			return n
		}
	}
	return MaxRequestBytes
}

// MaxQuestionnaireAnswerBytes is the largest answer body the
// dtr-questionnaire-fetch leg carries: a $questionnaire-package or
// $next-question answer, whose dependency closure can run well past the
// network's 8 MiB. The dtr-valueset-expand leg's $expand answer has the same
// limit: the value sets a package leaves out for their size are the ones a
// client expands. It is the bound the gateways' strict JSON scan reads a
// body to, as MaxAttachmentBytes is.
const MaxQuestionnaireAnswerBytes = 16 << 20 // 16 MiB

// MaxQuestionnaireAnswerEnvelopeBytes caps the sealed envelope that carries a
// questionnaire answer: a body at MaxQuestionnaireAnswerBytes, with its answer
// frame and seal, base64 in the envelope, plus room for its metadata.
const MaxQuestionnaireAnswerEnvelopeBytes = 22 << 20 // 22 MiB

// responseCaps are the legs whose answer has a limit of its own, by the leg's
// flat transaction type: the answer envelope's limit and the answer body's.
// Every other leg's answer is held to MaxResponseBytes.
var responseCaps = map[string]struct{ envelope, body int }{
	"dtr-questionnaire-fetch": {MaxQuestionnaireAnswerEnvelopeBytes, MaxQuestionnaireAnswerBytes},
	"dtr-valueset-expand":     {MaxQuestionnaireAnswerEnvelopeBytes, MaxQuestionnaireAnswerBytes},
}

// MaxResponseBytesFor returns the answer envelope limit of the leg named by
// txType, in either form of its name: its own limit when it has one, and
// MaxResponseBytes for every other leg and for a name no leg has.
func MaxResponseBytesFor(txType string) int {
	if c, ok := responseCapsOf(txType); ok {
		return c.envelope
	}
	return MaxResponseBytes
}

// MaxResponseBodyBytesFor returns the answer body limit of the leg named by
// txType, in either form of its name: its own limit when it has one, and
// MaxResponseBytes for every other leg and for a name no leg has.
func MaxResponseBodyBytesFor(txType string) int {
	if c, ok := responseCapsOf(txType); ok {
		return c.body
	}
	return MaxResponseBytes
}

func responseCapsOf(txType string) (struct{ envelope, body int }, bool) {
	if flat, ok := FlatTransactionType(txType); ok {
		c, ok := responseCaps[flat]
		return c, ok
	}
	return struct{ envelope, body int }{}, false
}

// AnswerMaxBytesHeader is the header on POST /route in which a requester
// states the largest answer envelope it reads, in bytes, as decimal digits.
// The SDK's requesters send their leg's MaxResponseBytesFor. A request without
// it reads MaxResponseBytes, the limit every requester before it has.
const AnswerMaxBytesHeader = "X-SHN-Answer-Max-Bytes"

// EffectiveAnswerLimit returns the answer envelope limit a request on the leg
// named by txType is held to, from the value it stated in
// AnswerMaxBytesHeader. A value between MaxResponseBytes and the leg's own
// limit is taken as stated, and one above the leg's limit, however many digits
// it has, is the leg's limit. An absent or unreadable value (anything but
// decimal digits) is MaxResponseBytes, and so is one below it: every leg
// carries MaxResponseBytes, and no requester can ask for less.
func EffectiveAnswerLimit(txType, stated string) int {
	leg := MaxResponseBytesFor(txType)
	n, ok := readAnswerLimit(stated)
	switch {
	case !ok || n <= MaxResponseBytes:
		return MaxResponseBytes
	case n >= int64(leg):
		return leg
	default:
		return int(n)
	}
}

// readAnswerLimit reads a stated limit: one or more decimal digits, nothing
// else. Leading zeros are read as zeros, and a value of more than 18
// significant digits, past any leg's limit, reads as math.MaxInt64.
func readAnswerLimit(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < '0' || c > '9' {
			return 0, false
		}
	}
	digits := strings.TrimLeft(s, "0")
	if len(digits) > 18 {
		return math.MaxInt64, true
	}
	var n int64
	for i := 0; i < len(digits); i++ {
		n = n*10 + int64(digits[i]-'0')
	}
	return n, true
}
