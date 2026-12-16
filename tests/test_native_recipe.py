"""Keep the fixed diagnostic config compatible with Codex's retry sections."""
from pathlib import Path
import re
import tomllib
import unittest


RECIPE = Path(__file__).resolve().parents[1] / "internal/adapters/lima/native.sh"


class NativeRecipeTest(unittest.TestCase):
    def test_unprepared_retry_fields_are_in_supported_sections(self):
        blocks = re.findall(r'''^  cat > "\$record/native\.toml" <<'TOML'\n(.*?)^TOML$''',
                            RECIPE.read_text(), re.MULTILINE | re.DOTALL)
        self.assertEqual(len(blocks), 1)
        config = tomllib.loads(blocks[0])
        features = config["features"]
        provider = config["model_providers"]["factory_fixture"]
        self.assertIs(features["unbounded_connection_retries"], False)
        self.assertNotIn("unbounded_connection_retries", config)
        self.assertNotIn("unbounded_connection_retries", provider)
        for key in ("request_max_retries", "stream_max_retries"):
            self.assertNotIn(key, config)
            self.assertNotIn(key, features)
            self.assertIs(type(provider[key]), int)
            self.assertEqual(provider[key], 0)
