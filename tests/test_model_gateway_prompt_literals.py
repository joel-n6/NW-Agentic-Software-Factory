import hashlib
import json
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch


REPO = Path(__file__).resolve().parents[1]
GATEWAY = runpy.run_path(str(REPO / "scripts/check-model-gateway.py"))


def render(prompt, *, public_task=True):
    return GATEWAY["render_gateway"](
        {"GATEWAY_PORT": 8443}, "127.0.0.1:9443", 7443,
        management=False, correlation=True,
        upstream_peer=(Path("/private/tmp/local-fake-ca.pem"), "approved.test"),
        text_only=True, output_tokens=512, public_prompt=prompt, public_task_message=public_task,
        credential_file=Path("/private/tmp/local-fake-token"), host_header="approved.test",
    )


class GatewayPromptLiteralTest(unittest.TestCase):
    def test_dollars_quotes_and_newlines_preserve_exact_filter(self):
        for prompt in (
            'Propose one change to the public file first.py.\nRead "$record" and leave ${NAME} intact.\n',
            'Propose one change to the public file second.py.\nUse café, ${NAME} and the text "$record".\n',
            'Propose one change to the public file route.py.\nUse $record, GATEWAY_PORT, '
            '127.0.0.1:UPSTREAM_PORT, 127.0.0.1:AUTHORIZE_PORT and '
            '__FACTORY_REVIEWED_CEL_PROMPT_LITERAL__ as literal text.\n',
        ):
            with self.subTest(prompt=prompt):
                route = render(prompt)
                _, separator, term = route.partition("item.content[0].text == ")
                self.assertTrue(separator)
                decoded, end = json.JSONDecoder().raw_decode(term)
                self.assertEqual(decoded, prompt)
                self.assertNotIn("$", term[:end])
                self.assertIn(r"\u0024", term[:end])
                self.assertTrue(term[end:].startswith(").map(item,"))

    def test_existing_clamp_route_unchanged(self):
        native = runpy.run_path(str(REPO / "internal/adapters/lima/native.py"))
        self.assertEqual(
            hashlib.sha256(render(native["CLAMP_PROMPT"], public_task=False).encode()).hexdigest(),
            "07cc9e8d5ae92b954a977360a9d865a62efe639517377534b42558916bd69f18",
        )

    def test_yaml_does_not_reject_or_fold_prompt_characters(self):
        sensitive = "".join(chr(cp) for cp in (*range(0x7F, 0xA0), 0x2028, 0x2029, 0xFFFE, 0xFFFF))
        prompt = "Propose one change to the public file characters.py.\n" + sensitive
        term = render(prompt).partition("item.content[0].text == ")[2]
        decoded, end = json.JSONDecoder().raw_decode(term)
        self.assertEqual(decoded, prompt)
        self.assertFalse(set(sensitive) & set(term[:end]))

    def test_validation_does_not_include_a_route_diagnostic(self):
        error = subprocess.CalledProcessError(1, ["--validate-only"], stderr=b"private prompt")
        with patch.object(subprocess, "run", side_effect=error) as validator:
            with self.assertRaisesRegex(RuntimeError, "^gateway route validation failed$") as raised:
                with GATEWAY["gateway_process"](Path("gateway"), REPO, Path("route.yaml"), (), ""):
                    self.fail("failed validation started gateway")
            self.assertTrue(raised.exception.__suppress_context__)
            self.assertEqual(validator.call_args.kwargs["stderr"], subprocess.DEVNULL)


if __name__ == "__main__":
    unittest.main()
