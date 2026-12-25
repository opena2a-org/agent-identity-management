"""Tests for the interim attack-class -> Threat Matrix technique mapping."""
import json
import re
from pathlib import Path

from aim_sdk.telemetry import (
    INTERIM_ATTACK_CLASS_MAP,
    KNOWN_TECHNIQUE_IDS,
    MATRIX_SNAPSHOT_VERSION,
    interim_technique_fields,
    is_technique_id_format,
    is_valid_technique_id,
    map_attack_class,
)
from aim_sdk.telemetry.technique_mapping import _normalize

#: The matrix's published ``technique-ids.json``, copied whole with its version
#: and commit. The TypeScript SDK holds the same file, and its test
#: (``src/telemetry/technique-mapping.test.ts``) checks the two are equal.
MATRIX_IDS_PATH = Path(__file__).resolve().parent / "fixtures" / "threat_matrix" / "technique-ids.json"
MATRIX_IDS = json.loads(MATRIX_IDS_PATH.read_text(encoding="utf-8"))


def test_matrix_file_names_its_version_and_commit():
    assert list(MATRIX_IDS) == ["version", "matrixCommit", "ids"]
    assert re.fullmatch(r"[0-9a-f]{40}", MATRIX_IDS["matrixCommit"])
    assert len(set(MATRIX_IDS["ids"])) == len(MATRIX_IDS["ids"])


def test_known_ids_equal_the_ids_of_the_matrix_file():
    assert sorted(KNOWN_TECHNIQUE_IDS) == sorted(MATRIX_IDS["ids"])


def test_snapshot_version_equals_the_version_of_the_matrix_file():
    assert MATRIX_SNAPSHOT_VERSION == MATRIX_IDS["version"]


def test_every_mapped_technique_is_a_known_id():
    for entry in INTERIM_ATTACK_CLASS_MAP.values():
        assert entry.technique_id in KNOWN_TECHNIQUE_IDS


def test_known_id_count_snapshot():
    assert len(KNOWN_TECHNIQUE_IDS) == 61


def test_snapshot_label_is_the_matrix_version_the_id_list_was_compared_with():
    assert MATRIX_SNAPSHOT_VERSION == "1.2"


def test_map_attack_class_normalizes_and_aliases():
    assert map_attack_class("prompt-injection").technique_id == "T-1003"
    assert map_attack_class("Indirect Injection").technique_id == "T-4002"
    assert map_attack_class("RAG").technique_id == "T-2002"
    assert map_attack_class("multiturn").technique_id == "T-2004"
    assert map_attack_class("unknown-class") is None
    assert map_attack_class(None) is None


def test_normalize_collapses_separators():
    assert _normalize("Multi Turn") == "multi-turn"
    assert _normalize("tool_output") == "tool-output"


def test_validators():
    assert is_valid_technique_id("T-2002")
    assert not is_valid_technique_id("T-9999")  # well-formed but not in snapshot
    assert not is_valid_technique_id("nope")
    assert is_technique_id_format("T-9999")  # format-only accepts newer IDs
    assert not is_technique_id_format("T-99")


def test_interim_technique_fields_always_returns_source():
    known = interim_technique_fields("indirect")
    assert known == {"technique_id": "T-4002", "technique_source": "interim-mapping"}
    unknown = interim_technique_fields("never-heard-of-it")
    assert unknown == {"technique_id": None, "technique_source": "interim-mapping"}
