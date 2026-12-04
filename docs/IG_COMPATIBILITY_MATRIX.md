# Smart Gateway Da Vinci IG Compatibility Matrix

<!-- GENERATED FILE — do not edit by hand. Regenerated from the SDK's native contract lines with each SDK release. -->

Across Da Vinci IG versions the network carries every message as sent, as if the two
participants were integrated directly. Translation between IG versions is not offered
(participant protocol §8.6). This page states what happens when two participants are on
different lines, and the lines each contract has.

## Across lines

- **A pair that shares a line** routes each leg at the highest line both declare.
- **A recipient that declares no lines** is not treated as disagreeing: each leg routes at
  the sending gateway's own highest declared line, and nothing is recorded or refused for it.
- **A pair that shares none** (the recipient declares lines, none of them the sender's) is
  built natively at a line the recipient declares, where the sending gateway can build it
  there. Otherwise, from shn-gateway v0.62.0, the message is carried as sent, at the sending
  gateway's own highest declared line, and the carry is recorded (the observer event
  `contract.line-carried`, and `LineCarried` in the exchange record). From shn-gateway
  v0.63.0 a participant's gateway translates nothing; before v0.63.0 every gateway
  translated.
- **An answer** stamped with another line than its leg was routed at is relayed as sent, from
  shn-gateway v0.62.0. From shn-gateway v0.63.0 a payer's questionnaire package answer is
  carried exactly: its parameter names are not renamed into the provider's line.
- **Refusing instead is a participant's own choice.** From shn-gateway v0.62.0, a participant
  that sets `REQUIRE_SHARED_LINE=true` on its own gateway refuses a pair that shares no line,
  `422` naming the contract, the leg and both participants' declared lines, recorded as
  `routing`, and refuses an answer stamped with another line than its leg was routed at.

## Lines by contract

| Contract | Lines |
|---|---|
| pa.crd | 2.0, 2.1, 2.2 |
| pa.dtr | 2.0, 2.1, 2.2 |
| pa.pas | 2.0, 2.1, 2.2 |

PDex has no line. From shn-gateway v0.62.0 no gateway declares a PDex contract line, and
from shn-gateway v0.63.0 no gateway builds an ExplanationOfBenefit or any other PDex
resource.

---

This file is generated from the SDK's native contract lines on every release; nothing in
it is written by hand.
