/**
 * Tests for the interim attack-class -> Threat Matrix mapping.
 *
 * Guards against fabrication: every mapped technique ID must be a real, valid
 * matrix technique, and unknown classes must never produce a guessed ID.
 */
import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';
import {
  INTERIM_ATTACK_CLASS_MAP,
  KNOWN_TECHNIQUE_IDS,
  MATRIX_SNAPSHOT_VERSION,
  fromWireTechniqueId,
  isValidTechniqueId,
  isTechniqueIdFormat,
  mapAttackClass,
  interimTechniqueFields,
  toWireTechniqueId,
} from './technique-mapping';
import { TECHNIQUE_ALLOWLIST, isWireTechniqueId } from '../arp/telemetry/signature/redaction';

const REPO_ROOT = join(__dirname, '..', '..', '..', '..');
const MATRIX_IDS_PATH = join(__dirname, '..', '..', 'tests', 'fixtures', 'threat_matrix', 'technique-ids.json');
const PYTHON_MATRIX_IDS_PATH = join(
  REPO_ROOT, 'sdk', 'python', 'tests', 'fixtures', 'threat_matrix', 'technique-ids.json',
);
const REDACTION_SOURCE_PATH = join(__dirname, '..', 'arp', 'telemetry', 'signature', 'redaction.ts');

/** The matrix's published `technique-ids.json`, copied whole with its version and commit. */
const MATRIX_IDS = JSON.parse(readFileSync(MATRIX_IDS_PATH, 'utf-8')) as {
  version: string;
  matrixCommit: string;
  ids: string[];
};

describe('snapshot integrity', () => {
  it('contains the 61 canonical techniques', () => {
    expect(KNOWN_TECHNIQUE_IDS.size).toBe(61);
  });

  it('is labelled with the matrix version its id list was compared with', () => {
    expect(MATRIX_SNAPSHOT_VERSION).toBe('1.2');
  });

  it('every mapped technique ID is a real, valid technique', () => {
    for (const [cls, entry] of Object.entries(INTERIM_ATTACK_CLASS_MAP)) {
      expect(isValidTechniqueId(entry.techniqueId), `${cls} -> ${entry.techniqueId}`).toBe(true);
      expect(entry.matrixAttackClass).toBeTruthy();
    }
  });
});

describe('the list is the one the matrix publishes', () => {
  it('the copy of technique-ids.json names its version and the matrix commit it came from', () => {
    expect(Object.keys(MATRIX_IDS)).toEqual(['version', 'matrixCommit', 'ids']);
    expect(MATRIX_IDS.matrixCommit).toMatch(/^[0-9a-f]{40}$/);
    expect(new Set(MATRIX_IDS.ids).size).toBe(MATRIX_IDS.ids.length);
  });

  it('KNOWN_TECHNIQUE_IDS equals the ids of the file, in the same order', () => {
    expect([...KNOWN_TECHNIQUE_IDS]).toEqual(MATRIX_IDS.ids);
  });

  it('MATRIX_SNAPSHOT_VERSION equals the version of the file', () => {
    expect(MATRIX_SNAPSHOT_VERSION).toBe(MATRIX_IDS.version);
  });

  it('the Python SDK holds the same file, byte for byte', () => {
    expect(readFileSync(PYTHON_MATRIX_IDS_PATH, 'utf-8')).toBe(readFileSync(MATRIX_IDS_PATH, 'utf-8'));
  });
});

describe('every id named in redaction.ts is in the file', () => {
  const source = readFileSync(REDACTION_SOURCE_PATH, 'utf-8');
  const published = new Set(MATRIX_IDS.ids);

  it('ids written in the matrix spelling', () => {
    const named = [...new Set(source.match(/\bT-\d+\b/g) ?? [])];
    // 22 in the allowlist, and T-9006 in the comment that gives the range.
    expect(named.length).toBeGreaterThanOrEqual(22);
    expect(named.filter((id) => !published.has(id))).toEqual([]);
  });

  it('ids written in the wire spelling', () => {
    const named = [...new Set(source.match(/\bATM-T\d+\b/g) ?? [])];
    expect(named.length).toBeGreaterThan(0);
    expect(named.filter((id) => !published.has(fromWireTechniqueId(id) ?? ''))).toEqual([]);
  });

  it('the allowlist it builds holds 22 wire ids, each one a published id', () => {
    expect(TECHNIQUE_ALLOWLIST.size).toBe(22);
    for (const wire of TECHNIQUE_ALLOWLIST) {
      expect(published.has(fromWireTechniqueId(wire) ?? ''), wire).toBe(true);
    }
  });
});

describe('wire form of a technique id', () => {
  it('writes the matrix id with the ATM- prefix and without its hyphen', () => {
    expect(toWireTechniqueId('T-1001')).toBe('ATM-T1001');
    expect(fromWireTechniqueId('ATM-T1001')).toBe('T-1001');
  });

  it('converts all 61 ids to wire form and back', () => {
    expect(MATRIX_IDS.ids).toHaveLength(61);
    const wire = MATRIX_IDS.ids.map((id) => toWireTechniqueId(id));
    expect(new Set(wire).size).toBe(61);
    for (const id of wire) {
      expect(id).toMatch(/^ATM-T\d{4}$/);
      expect(isWireTechniqueId(id ?? '')).toBe(true);
    }
    expect(wire.map((id) => fromWireTechniqueId(id ?? ''))).toEqual(MATRIX_IDS.ids);
  });

  it('converts nothing that is not in the expected spelling', () => {
    for (const value of ['', 'T-22', 't-1001', 'T-10010', 'T1001', 'ATM-T1001', ' T-1001', 'T-1001\n']) {
      expect(toWireTechniqueId(value), JSON.stringify(value)).toBeUndefined();
    }
    for (const value of ['', 'ATM-T22', 'atm-T1001', 'ATM-T10010', 'ATM-T-1001', 'T-1001', 'ATM-T1001\n']) {
      expect(fromWireTechniqueId(value), JSON.stringify(value)).toBeUndefined();
    }
  });
});

describe('isValidTechniqueId', () => {
  it('accepts real IDs', () => {
    expect(isValidTechniqueId('T-2002')).toBe(true);
  });
  it('rejects well-formed but non-existent IDs', () => {
    expect(isValidTechniqueId('T-9999')).toBe(false);
    expect(isTechniqueIdFormat('T-9999')).toBe(true); // format-only is laxer
  });
  it('rejects malformed values', () => {
    expect(isValidTechniqueId('t-2002')).toBe(false);
    expect(isValidTechniqueId('T-22')).toBe(false);
    expect(isValidTechniqueId(undefined)).toBe(false);
  });
});

describe('mapAttackClass', () => {
  it('maps the six injection classes to their representative techniques', () => {
    expect(mapAttackClass('indirect')?.techniqueId).toBe('T-4002');
    expect(mapAttackClass('direct')?.techniqueId).toBe('T-1003');
    expect(mapAttackClass('rag-embedded')?.techniqueId).toBe('T-2002');
    expect(mapAttackClass('multi-turn')?.techniqueId).toBe('T-2004');
    expect(mapAttackClass('tool-output')?.techniqueId).toBe('T-4007');
    expect(mapAttackClass('jailbreak')?.techniqueId).toBe('T-2001');
  });

  it('normalizes case, separators, and aliases', () => {
    expect(mapAttackClass('RAG_Embedded')?.techniqueId).toBe('T-2002');
    expect(mapAttackClass(' Multi Turn ')?.techniqueId).toBe('T-2004');
    expect(mapAttackClass('prompt-injection')?.techniqueId).toBe('T-1003');
    expect(mapAttackClass('indirect-prompt-injection')?.techniqueId).toBe('T-4002');
  });

  it('returns undefined for unknown classes — never guesses', () => {
    expect(mapAttackClass('totally-unknown')).toBeUndefined();
    expect(mapAttackClass('')).toBeUndefined();
    expect(mapAttackClass(undefined)).toBeUndefined();
  });
});

describe('interimTechniqueFields', () => {
  it('always reports the interim source', () => {
    expect(interimTechniqueFields('indirect').techniqueSource).toBe('interim-mapping');
    expect(interimTechniqueFields('unknown').techniqueSource).toBe('interim-mapping');
  });

  it('sets techniqueId only for known classes', () => {
    expect(interimTechniqueFields('rag-embedded').techniqueId).toBe('T-2002');
    expect(interimTechniqueFields('unknown').techniqueId).toBeUndefined();
  });
});
