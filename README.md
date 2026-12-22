# Kelvin support inbox review queue

This Go tool reads the day's sample inbox and service ticket export. It returns one review decision per message, with grounded draft replies for straightforward service status requests. It has no external dependencies, model calls, email integration, or ticket writes.

## Run the sample

From this directory, with Go 1.22 or newer:

```sh
go run .
```

Pass `-input path/to/inbox.json` after the command to use another file with the same structure. The JSON report goes to standard output. [Sample output](sample/review-queue.json) records all 24 decisions. [Client note](CLIENT-NOTE.md) describes the proposed pilot.

[Watch the short terminal demo](demo/kelvin-inbox-demo.mp4) to see the sample run, a safety escalation, a routine status draft, and the tests.

## What the sample shows

- **8 drafts for review.** The reply uses a single exact ticket match and a supported status from the snapshot. Message `m24` demonstrates case-insensitive and space-separated ticket IDs and a Hinglish reply.
- **3 follow-ups to consolidate.** For example, it links `m01` and `m07` to the later `m15` complaint and holds the earlier drafts.
- **13 messages routed to staff.** A burning smell goes to urgent safety review, an identity-document message goes to restricted review, and an incomplete reference or a ticket missing from the export goes to manual lookup. Refunds, cancellations, complaints, and other requests get their own queues.

The output contains message IDs, routing reasons, and limited ticket facts. It omits raw email content, source phone numbers, and identity-document numbers. The input file is the [synthetic fixture supplied by ID8NXT](https://hiring.id8devhub.com/datasets/client-inbox.json). For a real inbox, join results back to messages inside the support tool under its existing access controls.

The prototype groups status follow-ups by ticket ID because the sample contains no sender identifier. In production, verify the sender against the ticket and group only authorized messages from the same customer. Status age and appointment checks compare the ticket export to each message's timestamp so a historical replay is reproducible. At review time, a live lookup would still be needed. The routing vocabulary is deliberately small and has only been exercised on the sample and targeted tests.

## Verify

```sh
go test ./...
go run . | diff - sample/review-queue.json
```

The tests cover all 24 output records, verify that the sample's safety and privacy cases produce no draft, and exercise ambiguity, stale snapshots, and invalid or already-started appointment windows.
