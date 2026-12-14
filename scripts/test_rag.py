import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import rag


class RetrievalTests(unittest.TestCase):
    def test_project_queries_return_verifiable_lines(self):
        examples = [
            ("Where is TicketDeliveryProcessor defined?", "type TicketDeliveryProcessor struct"),
            ("How does email retry work?", "email_notifications"),
            ("How does check-in work?", "APPROVED"),
            ("What happens after payment approval?", "COMPLETED"),
            ("Como o worker entrega os ingressos depois do pagamento?", "SALE_COMPLETED"),
        ]
        for question, expected in examples:
            with self.subTest(question=question):
                hits = rag.retrieve(question, limit=3)
                self.assertTrue(any(expected in hit["text"] for hit in hits))
                for hit in hits:
                    lines = (rag.ROOT / hit["path"]).read_text(encoding="utf-8").splitlines()
                    excerpt = "\n".join(lines[hit["first"] - 1:hit["last"]])
                    self.assertEqual(excerpt.rstrip(), hit["text"])

    def test_only_current_tracked_sources(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            (root / "docs").mkdir()
            source = root / "docs/flow.md"
            source.write_text("# Fluxo\nAntes")
            (root / ".env").write_text("segredo")
            (root / "docs/link.md").symlink_to(root / ".env")
            subprocess.run(["git", "add", "-f", ".env", "docs"], cwd=root, check=True)
            (root / "docs/private.md").write_text("segredo")
            source.write_text("# Fluxo\nEmissão de ingressos")
            self.assertEqual(rag.retrieve("segredo", root), [])
            self.assertEqual(rag.retrieve("emissao de tickets", root)[0]["path"], "docs/flow.md")

    def test_empty_file_and_empty_query(self):
        self.assertEqual(list(rag.chunks("empty.go", "")), [])
        self.assertEqual(rag.retrieve("???"), [])

    def test_long_chunk_keeps_overlap_and_line_numbers(self):
        text = "\n".join(["# Reserva"] + [str(n) for n in range(1, 51)])
        first, second = rag.chunks("docs/test.md", text)
        self.assertEqual((first[1], first[2], second[1], second[2]), (1, 36, 33, 51))
        self.assertEqual(first[-1].splitlines()[-4:], second[-1].splitlines()[:4])

    @patch("rag.generate")
    def test_no_generation_without_evidence(self, generate):
        with patch("sys.argv", ["rag.py", "--model", "local", "xyznotfound"]), \
                patch("sys.stdout", new_callable=io.StringIO) as output:
            self.assertEqual(rag.main(), 0)
        self.assertIn("No matching evidence", output.getvalue())
        generate.assert_not_called()


class GenerationTests(unittest.TestCase):
    hits = [dict(path="docs/flows.md", first=1, last=2, text="Reserved by the worker")]

    @patch("rag.http.client.HTTPConnection")
    def test_model_receives_evidence_and_uses_numbered_source(self, connection):
        response = connection.return_value.getresponse.return_value
        response.status = 200
        response.read.return_value = b'{"message":{"content":"In the worker [1]."}}'
        self.assertEqual(rag.generate("local", "Where?", self.hits), "In the worker [1].")
        connection.assert_called_once_with("127.0.0.1", 11434, timeout=120)
        method, path, data, _ = connection.return_value.request.call_args.args
        self.assertEqual((method, path), ("POST", "/api/chat"))
        prompt = json.loads(data)["messages"][1]["content"]
        self.assertIn("[1] docs/flows.md:1-2\nReserved by the worker", prompt)
        self.assertIn("Where?", prompt)
        self.assertIn("Answer in English", json.loads(data)["messages"][0]["content"])

    @patch("rag.http.client.HTTPConnection")
    def test_invalid_or_missing_citations_and_model_errors(self, connection):
        response = connection.return_value.getresponse.return_value
        response.status = 200
        for answer in ("No citations", "Invalid [0]", "Unknown [1] [2]"):
            response.read.return_value = json.dumps({"message": {"content": answer}})
            with self.assertRaisesRegex(ValueError, "citations"):
                rag.generate("local", "Where?", self.hits)
        response.status = 404
        with self.assertRaisesRegex(ValueError, "404"):
            rag.generate("local", "Where?", self.hits)


if __name__ == "__main__":
    unittest.main()
