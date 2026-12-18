"""Checks that openapi.yaml is valid YAML for strict parsers.

scripts/generate_redoc.py (the API reference of the docs site) reads the spec
with PyYAML, which rejects some plain scalars that oapi-codegen accepts, such
as an unquoted `{key: value}` inside a description.

Run: python3 -m unittest scripts/test_openapi_yaml.py
"""

from __future__ import annotations

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent


class OpenAPIYamlTest(unittest.TestCase):
    def test_spec_parses_with_pyyaml(self) -> None:
        spec = yaml.safe_load((ROOT / 'openapi.yaml').read_text(encoding='utf-8'))
        self.assertIn('paths', spec)
        self.assertIn('/auth/change-password', spec['paths'])


if __name__ == '__main__':
    unittest.main()
