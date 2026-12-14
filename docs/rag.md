# Ask questions about Sales Event

Use the project RAG to find the code and documentation behind a business flow.
The CLI runs from a Git checkout with Python 3.10 or newer and SQLite FTS5.
It uses the Python standard library. The API, database and workers can stay offline.

## Find evidence

Run these commands from the repository root.

```sh
python3 scripts/rag.py "Where is TicketDeliveryProcessor defined?"
python3 scripts/rag.py -k 3 "How does email retry work?"
python3 scripts/rag.py --json "How does check-in work?"
```

The default command prints ranked excerpts and their file paths with inclusive,
one-based line ranges. The JSON option returns each complete passage with
`path`, `first`, `last` and `text`. Source quotations retain their original
language. You can search in English or Portuguese.

## Generate an answer

In Codex, ask a question about the project and request a source-backed answer.
The repository guide describes how to retrieve and verify the evidence. To
inspect the prompt or use it with another assistant, run the following command.

```sh
python3 scripts/rag.py --context "When does an email reach DEAD_LETTER?"
```

For direct generation, start Ollama with a locally installed chat model.
Replace `MODEL_NAME` with its name.

```sh
python3 scripts/rag.py --model MODEL_NAME "When does an email reach DEAD_LETTER?"
```

Only `--model` sends the question and retrieved passages to the local Ollama
endpoint at `127.0.0.1:11434/api/chat`. Select a model that runs locally.
The prompt requests an English answer with numbered citations. The CLI rejects
missing or out-of-range citations and skips generation when retrieval finds
nothing. Verify claims against the listed files. A valid citation number alone
cannot establish that the passage supports a claim.

## How retrieval works

1. Git lists tracked Markdown files in `docs/`, the root README, Go files in
   `cmd/`, `internal/` and `tests/`, SQL migrations, `go.mod` and the Makefile.
   The CLI excludes this guide and symbolic links. It reads the working copies,
   including local edits. Keep sensitive material out of those files.
2. The CLI splits sources at headings and declarations. Long sections use
   36-line windows with four lines of overlap.
3. Each query builds a temporary in-memory SQLite FTS5 index. Ranking combines
   BM25, term coverage, exact Go declarations and heading matches. A small
   vocabulary maps common English and Portuguese domain terms.
4. The CLI returns up to five passages by default, with at most two per file.
   Use `-k` to request one to eight passages. Model prompts include up to
   2,400 characters per passage.

Retrieval is lexical. Try an event name, table or Go symbol if a paraphrase
misses the relevant code. The index never queries live sales or customer data.

## Verify locally

```sh
python3 -B scripts/test_rag.py -v
```

The tests check real project questions, citation ranges, source selection,
chunk overlap, missing evidence and the model protocol with a simulated server.
