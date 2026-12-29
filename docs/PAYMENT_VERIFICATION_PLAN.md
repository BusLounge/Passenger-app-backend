# Payment Verification: Problems, Changes and Tests

> **Status:** proposal, nothing here is implemented. Based on commit `c4b81d3` and the Flutter app's working copy on 2 December 2026 (`37bebc9` plus uncommitted edits).
> **Do not push this file while the GitHub repo is public.** It describes how payments can be bypassed, and the fixes aren't live.

## 1. The short version

The server often believes the **app** when it says "the customer paid". The app runs on the customer's phone, so anyone can change it or call the API without it. The server should believe only the **payment company** (the gateway).

| # | Problem | Effect | Priority |
|---|---|---|---|
| 1 | Wallet top-up credits any amount the app sends | Free wallet money, which can be spent or withdrawn | **Urgent** |
| 2 | A booking can be confirmed without payment | Free tickets and lounge bookings | **High** |
| 3 | The app supplies some of the prices | Pay less than the real price | **High** |
| 4 | Payment notifications don't reach bookings | We can't yet rely on them to confirm bookings | **High** |
| 5 | PayHere's signature leaves important fields unprotected | One real payment could be credited many times | **High** |
| 6 | Other payment endpoints have the same weakness | Free orders and transport | **High** |
| 7 | Saved cards are never charged | Free bookings and top-ups | **High** |
| 8 | The same booking can be confirmed twice at once | Duplicate bookings | Medium |

**Proposed solution:** one piece of server code decides whether a payment is real. It asks the gateway or uses a checked notification, and compares the order, amount and currency with the server's own records. No proof means no booking and no wallet credit.

## 2. Background

| Term | Meaning |
|---|---|
| **Gateway** | The company that takes the money. We use **PayHere** and **Payable** |
| **Intent** | A temporary reservation. Seats are held for 10 minutes while the customer pays |
| **Confirm** | Turning an intent into a real booking |
| **Webhook** | A message the gateway sends directly to our server after a payment |
| **Signature** | A code in the webhook, made with a secret that only we and the gateway know. It shows that the fields it covers weren't changed |
| **Status check** | Our server asking the gateway "was this paid?" |

**How it works today**

```mermaid
sequenceDiagram
    participant App
    participant Server
    participant Gateway
    App->>Server: Create intent
    App->>Gateway: Customer pays (or doesn't)
    App->>Server: "Paid, please confirm"
    Note over Server: Believes the app
    Server-->>App: Booking confirmed
```

**How it should work**

```mermaid
sequenceDiagram
    participant App
    participant Server
    participant Gateway
    App->>Server: Create intent
    App->>Gateway: Customer pays (or doesn't)
    App->>Server: "Please confirm"
    Server->>Gateway: Was this order paid? How much?
    Gateway-->>Server: Paid, LKR 2,500
    Note over Server: Compare with our own record
    Server-->>App: Confirmed, or "payment pending"
```

## 3. How sure we are

Each problem is labelled with its evidence:

- **Proven:** a temporary test ran the real code and showed it. The test is not in the repo; §6 includes a permanent version.
- **Read in code:** follows from the code, but has not been run end to end.
- **From schema:** follows from the 27 November 2026 database dump. The live database may differ.

Nothing was tested against a gateway, the live server or the live database.

## 4. The problems

### Problem 1: Wallet top-up credits any amount

**Evidence:** Proven (server). Read in code (app).

`ConfirmTopUp` ([wallet_handler.go:52](../internal/handlers/wallet_handler.go#L52)) takes an amount and a reference from the logged-in user. It checks only that the amount is positive, then adds it to the wallet. The database layer rejects a reference that was already used, but any new text passes.

The temporary test called the real handler with a fake database layer:

| Request | Result |
|---|---|
| `POST {"amount":100000,"gateway_reference":"made-up"}` | HTTP 200, 100,000 credited |
| `GET ?amount=50000&gateway_reference=made-up-2` | HTTP 200, 50,000 credited |

**Ordinary users can trigger this too.** In the app's `user_payment_methods_screen.dart`:
- Closing the PayHere screen without paying still calls the top-up (`onDismissed`, around line 740). A comment says this works around sandbox behaviour.
- Topping up with a saved card calls it directly (line 291), and no charge is made.

**Check it yourself:** read lines 52–95 of `wallet_handler.go` and look for any call to PayHere. There isn't one.

**Change:**
1. `GET /wallet/topup/hash`, which the app already calls before paying, saves an order: ID, user, amount, currency, status `pending`. This needs a new table.
2. The PayHere webhook credits the wallet only if it matches a pending order, and then marks that order `credited` in the same database transaction.
3. `ConfirmTopUp` stops adding money. It returns 200 if the order is credited, or 202 "pending" if not.

The current app treats anything other than 200 as "Could not confirm top-up. Pull down to refresh", so it keeps working with a less friendly message.

### Problem 2: A booking can be confirmed without paying

**Evidence:** Read in code.

`ConfirmBooking` ([booking_orchestrator_service.go:888](../internal/services/booking_orchestrator_service.go#L888)) checks payment only for the wallet. For everything else, line 971 says `For now, we trust the payment reference`. Any text is accepted. An empty reference also continues and creates a booking marked paid.

Example: create an intent, then call `POST /booking/confirm` with the intent ID and `payment_reference: "x"`.

**Check it yourself:** read lines 946–1011. Outside the wallet branch, nothing contacts a gateway.

**Change:** before creating bookings, ask the payment verifier (§5). If it has no proof, return "payment pending" and create nothing. Choose the gateway from the server's stored payment record, not from the app. The app's web flow sends no gateway name today, so the server labels those payments `payhere` even when they went through Payable.

### Problem 3: The app supplies some prices

**Evidence:** Read in code.

| Where | Value taken from the app |
|---|---|
| Lounge in a new intent, [line 700](../internal/services/booking_orchestrator_service.go#L700) | `transport_cost`, which may be negative |
| Lounge added to an intent, [line 1928](../internal/services/booking_orchestrator_service.go#L1928) and four similar lines | The whole `total_price` |
| Transport added later, [line 2510](../internal/services/booking_orchestrator_service.go#L2510) onwards | `transport_price` |

**Why it matters here:** verification compares the payment with the server's total. If the customer can lower that total, they can pay the lower amount and still pass. Problem 2's fix is incomplete without this one.

Already fixed in `c4b81d3`: a negative amount can no longer add money to a wallet.

**Change:** calculate prices on the server. Lounge prices already come from the database in `processLoungeIntent`. Transport prices can come from `GetLoungeTransportOptions`, by lounge, pickup location and vehicle, times quantity. Reject options that don't exist.

### Problem 4: Payment notifications don't reach bookings

**Evidence:** From schema (Payable). Read in code (PayHere).

- **Payable:** after starting a payment, the server saves the payment ID so the webhook can find the booking. The insert ([booking_intent_repository.go:553](../internal/database/booking_intent_repository.go#L553)) leaves out `payment_gateway`, which the dump shows as `NOT NULL` with no default. The insert should fail, and the code only logs a warning.
- **PayHere:** in the app's `payment_webview_screen.dart`, `notify_url` is empty (line 293), so this flow doesn't give PayHere our webhook address. The order ID sent is `INT-xxxxxxxx`, but the webhook ([line 1025](../internal/handlers/booking_orchestrator_handler.go#L1025)) looks for a stored payment ID or a full UUID.

This is why the app's own "please confirm" call is what makes bookings work today, and why waiting only for webhooks would stop bookings.

**Check it yourself:** search the Render logs for `Failed to store payment UID`. If it appears after each Payable payment, the first point is confirmed.

**Change:** save the gateway name, the order ID and the payment ID, and stop the payment if saving fails. In the app, set `notify_url`. On the server, look orders up by their stored order ID.

Also fix two smaller faults:
- The Payable webhook passes the older `TransactionID` field ([line 755](../internal/handlers/booking_orchestrator_handler.go#L755)), which can be empty. It should use `GetTransactionID()`.
- Retrying a payment fails, because [line 199](../internal/database/booking_intent_repository.go#L199) requires status `held` and the first try changed it.

### Problem 5: PayHere's signature leaves fields unprotected

**Evidence:** Proven (what the signature covers). The attack itself is read in code.

The signature covers the merchant ID, order ID, amount, currency and status. It does **not** cover `payment_id` or `custom_1`/`custom_2`, which the server uses for duplicate detection and to choose whose wallet to credit. Our check also uses our own merchant ID and ignores the one in the message.

| Change made to a correctly signed message | Accepted? |
|---|---|
| None | Yes |
| New `payment_id` and a different user | **Yes** |
| Different `merchant_id` | **Yes** |
| Different amount | No |

The app chooses where PayHere sends the message (`notify_url`). Someone could have one real, signed message sent to themselves, then send it to us repeatedly with a new `payment_id` each time. Each copy would look like a new top-up.

**Change:** credit each server-created **order ID** once only (Problem 1's table), take the user from that stored order, check the merchant ID, and require LKR. A repeated message should return 200 and do nothing. Today a repeated top-up returns 500.

### Problem 6: Other payment endpoints

**Evidence:** Read in code.

| Endpoint | Weakness |
|---|---|
| `POST /bookings/:id/confirm-payment` ([app_booking_handler.go:444](../internal/handlers/app_booking_handler.go#L444)) | Any non-wallet gateway name marks the booking paid |
| Lounge order payment ([lounge_booking_handler.go:1890](../internal/handlers/lounge_booking_handler.go#L1890)) | Same |
| `POST .../transport/:id/confirm-payment` ([booking_orchestrator_handler.go:1110](../internal/handlers/booking_orchestrator_handler.go#L1110)) | Same, and it doesn't check whose transport it is |
| Payment webhooks for `TRP-` orders ([lines 596](../internal/handlers/booking_orchestrator_handler.go#L596) and [965](../internal/handlers/booking_orchestrator_handler.go#L965)) | The amount isn't compared with our record. The hash endpoint will sign any order ID and amount, so a small PayHere payment could confirm a large order |

**Change:** send all of them through the same verifier, check ownership, and make the hash endpoint sign only orders the server knows, for the server's own amount.

While fixing transport, check one more thing: `AddTransportToBooking` returns an ID that the insert doesn't save, so confirming by that ID may update nothing while still returning success.

### Problem 7: Saved cards are never charged

**Evidence:** Read in code.

The app creates a reference such as `CARD-1234-<time>` and calls confirm. The server stores card tokens, but neither side was found sending a charge to a gateway.

**Change:** hide saved-card payment in the app, and reject `saved_card` on the server, until the server really charges the card.

### Problem 8: Confirming twice at the same moment

**Evidence:** Read in code.

`ConfirmBooking` reads the status, and changes it later in a separate step. If the app and a webhook confirm together, both can pass the check. Wallet payments have a similar gap: the balance is read without a lock ([wallet_repository.go:233](../internal/database/wallet_repository.go#L233)).

**Change:** claim the intent in one database update that succeeds only from an open status. Only the winner creates bookings. For wallets, use `UPDATE ... WHERE balance >= amount` and check that a row changed.

## 5. The payment verifier

New file: `internal/services/payment_verifier.go`. It answers one question: *is there proof that this order was paid in full?*

| Result | Meaning | What happens |
|---|---|---|
| `paid` | Order, amount, currency and status all match | Confirm |
| `pending` | No proof yet, or the gateway can't be reached | Create nothing; the app tries again |
| `failed` | Declined or cancelled | Create nothing; the customer can retry |
| `mismatch` | Paid, but the amount or order is wrong | Create nothing; flag for review |

- **Payable:** use the existing `CheckStatus` with the stored payment ID.
- **PayHere:** use a checked webhook stored by the server. If it hasn't arrived, use PayHere's [Retrieval API](https://support.payhere.lk/api-&-mobile-sdk/retrieval-api).
- **Wallet:** the successful deduction is the proof.
- **Free bookings (total 0):** no payment is needed, but only once Problem 3 is fixed.
- **Paid after the hold expires:** never silently lost. Flag it for refund or review.

**Retrieval API limits (from PayHere's page, last updated 4 September 2026):** it needs an App ID and Secret, live use needs our server's IP whitelisted, and it allows 20 requests per 10 seconds. An order can return several payments. The sample response shows two different amounts (50 and 500), so test in sandbox which one is the charged amount.

**Alternatives considered**

| Option | Why not on its own |
|---|---|
| Keep trusting the app | The cause of the problem |
| Wait only for webhooks | Broken for bookings today, and can be late or lost |
| Only ask the gateway | A customer who closes the app after paying would get no booking |
| **Ask on confirm, with webhooks as backup** | **Recommended** |

## 6. Proposed tests

Each test is written first and must fail before its fix.
**No DB** tests can be written now. **DB** tests need the test database (milestone M1 in [TESTING_AND_CI_PLAN.md](TESTING_AND_CI_PLAN.md)).

| ID | Problem | Test | Expected | Needs |
|---|---|---|---|---|
| T1 | 1 | Confirm a top-up with a made-up reference | No credit, 202 | No DB |
| T2 | 1 | Same, by GET | No credit, 202 | No DB |
| T3 | 1 | Webhook for a pending order with the right amount | Credited once, to the order's user | DB |
| T4 | 1 | Webhook for an unknown order, or a wrong amount | No credit | DB |
| T5 | 5 | Same signed message, new `payment_id` and user | No second credit | DB |
| T6 | 5 | Wrong merchant ID, or not LKR | Rejected | No DB |
| T7 | 5 | Same message twice | 200 both times, one credit | DB |
| T8 | 2 | Verifier: paid and everything matches | `paid` | No DB |
| T9 | 2 | Verifier: amount, currency or order differs | `mismatch` | No DB |
| T10 | 2 | Verifier: declined or cancelled | `failed` | No DB |
| T11 | 2 | Verifier: gateway timeout, error or empty status | `pending`, never `paid` | No DB |
| T12 | 2 | Confirm with an empty or made-up reference | No booking, "payment pending" | DB |
| T13 | 2 | Confirm after a real payment | Booking created | DB |
| T14 | 2 | Paid after the hold expired | No booking; flagged for review | DB |
| T15 | 3 | Negative or too-low `transport_cost` | Server price used, or rejected | DB |
| T16 | 3 | Add a lounge with `total_price` 0 | Server price used | DB |
| T17 | 3 | Unknown vehicle or pickup location | Rejected | DB |
| T18 | 4 | Start a Payable payment | Payment ID and gateway saved | DB |
| T19 | 4 | PayHere webhook with an `INT-` order | Finds the right intent | DB |
| T20 | 6 | Each endpoint in Problem 6 with a made-up reference | Not marked paid | DB |
| T21 | 6 | Confirm another user's transport | 403 | DB |
| T22 | 6 | `TRP-` webhook with a low amount | Not confirmed | DB |
| T23 | 6 | Ask for a hash for an unknown order or wrong amount | Rejected | DB |
| T24 | 7 | Pay with `saved_card` | Rejected | DB |
| T25 | 8 | App and webhook confirm together | One booking | DB |
| T26 | 8 | Two wallet payments together, balance for one | One succeeds | DB |

## 7. Order of work

| Step | Work | Covers | App change first? |
|---|---|---|---|
| 0 | Check the facts in §8 | – | No |
| 1 | Top-up orders; credit only from the webhook | 1, 5 | No (the message is less friendly until updated) |
| 2 | Reject `saved_card` | 7 | Hide the option at the same time |
| 3 | Server-side prices | 3 | Check that the app shows the same prices |
| 4 | Save payment records; fix notifications | 4 | Yes, for `notify_url` |
| 5 | Payment verifier on booking confirm | 2, 8 | **Yes:** handle "payment pending" |
| 6 | Same verifier on the other endpoints | 6 | **Yes** |

**Why the app goes first for steps 5 and 6:** the current app expects an immediate confirmation and may show an error to customers who have paid.

**If step 1 goes wrong:** top-ups stop being credited if PayHere's webhook can't reach the server. Prove one sandbox top-up through the webhook before deploying. Pending orders are kept, so they can be credited later.

Each step should be its own commit or pull request. Pushing the current branch deploys it, according to `TESTING_AND_CI_PLAN.md`.

## 8. Questions to answer first

| # | Question | How to find out | Why it matters |
|---|---|---|---|
| 1 | Are real users or money involved yet? | Product owner | If yes, step 1 is urgent |
| 2 | Were past top-ups really paid? | Compare wallet top-ups with PayHere's records | Finds credit given for free |
| 3 | Do PayHere top-up webhooks arrive? | Search Render logs for `Wallet top-up confirmed via PayHere IPN` | Step 1 depends on it |
| 4 | Do Payable payment IDs save? | Search Render logs for `Failed to store payment UID` | Confirms Problem 4 |
| 5 | Can we get PayHere API access and IP whitelisting? | PayHere support; Render's outbound IPs | Without it, PayHere relies on webhooks |
| 6 | Are PayHere's live ID and secret set on Render? | Render environment settings | If the secret is empty, the code uses a built-in sandbox secret, so webhooks could be forged |
| 7 | When does the app leave PayHere sandbox? | App team | All four payment screens have `sandbox: true` |
| 8 | Can saved-card payment be switched off? | Product owner | Needed for step 2 |
| 9 | Should the GitHub repo be private? | Repo owner | The code, including these weaknesses and the fallback sandbox secret, is readable by anyone |

## 9. Not covered here

- Refunds when wallet money is taken but creating the booking fails.
- Really charging saved cards.
- The wider test plan, which is in [TESTING_AND_CI_PLAN.md](TESTING_AND_CI_PLAN.md).
