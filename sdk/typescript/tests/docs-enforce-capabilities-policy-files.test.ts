import { describe, it, expect, beforeAll } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';
import { load } from 'js-yaml';

/**
 * Every policy file docs/use-cases/enforce-capabilities.md shows is in the form
 * `opena2a identity policy --file` loads.
 *
 * The guide tells a reader to create `policy.yaml` and load it. The CLI's
 * reader (packages/cli/src/identity/policy-file.ts in opena2a-org/opena2a)
 * refuses a file whole when it holds a key it does not know, so a policy the
 * page shows in another form reaches that reader as a refusal at the first
 * command they copy.
 *
 * THE FORM. The file is one mapping:
 *   - its only keys are `version`, `defaultAction` and `rules`;
 *   - `version` is text or a number;
 *   - `defaultAction` is "allow" or "deny";
 *   - `rules` is a list, and each rule is a mapping whose only keys are
 *     `capability`, `action`, `effect` and `plugins`;
 *   - `capability` is text that is not empty;
 *   - `action` is "allow" or "deny"; `effect` is read the same way. The page
 *     says to give one of the two, so a rule that gives both is a fault here,
 *     as is a rule that gives neither;
 *   - `plugins`, when present, is a list of at least one plugin name.
 *
 * The test reads the page without changing it. It takes every fenced block
 * whose info string's first word is `yaml` or `yml` in any letter case
 * (`YAML` and `Yml` are the same tag to a Markdown renderer), parses it with js-yaml
 * and holds it to the form. Every yaml block of this page is a policy file, so
 * none is left out. The CLI is not in this repository and is not run: the form
 * above is written here from its reader.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE = 'docs/use-cases/enforce-capabilities.md';

const TOP_KEYS: readonly string[] = ['version', 'defaultAction', 'rules'];
const RULE_KEYS: readonly string[] = ['capability', 'action', 'effect', 'plugins'];
const ACTIONS: readonly string[] = ['allow', 'deny'];
const YAML_TAGS: readonly string[] = ['yaml', 'yml'];

interface YamlBlock {
  /** 1-based line of the block's first code line in the document, for messages only. */
  line: number;
  /** The block's text, with the fence's indent taken off each line. */
  text: string;
}

/** The fenced code blocks of `markdown` whose info string's first word is `yaml` or `yml`, in any letter case. */
function yamlBlocks(markdown: string): YamlBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: YamlBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = line.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (YAML_TAGS.includes(open.tag.toLowerCase())) {
          const indent = open.indent;
          const text = lines
            .slice(open.start + 1, i)
            .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
            .join('\n');
          blocks.push({ line: open.start + 2, text });
        }
        open = null;
      }
      continue;
    }
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s{]*)/);
    if (fence && !(fence[2][0] === '`' && fence[3].includes('`'))) {
      open = { char: fence[2][0], length: fence[2].length, indent: fence[1].length, tag: fence[3], start: i };
    }
  }
  return blocks;
}

function isMapping(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

const shown = (value: unknown) => JSON.stringify(value) ?? String(value);

/** What keeps the policy `text` from the form the CLI loads; empty when nothing does. */
function policyFaults(text: string): string[] {
  let policy: unknown;
  try {
    policy = load(text);
  } catch (e) {
    return [`does not parse as YAML: ${e instanceof Error ? e.message.split('\n')[0] : String(e)}`];
  }
  if (!isMapping(policy)) return ['is not one mapping'];

  const faults: string[] = [];
  for (const key of Object.keys(policy)) {
    if (!TOP_KEYS.includes(key)) faults.push(`has the unknown key ${shown(key)}`);
  }
  if ('version' in policy && typeof policy.version !== 'string' && typeof policy.version !== 'number') {
    faults.push(`version is ${shown(policy.version)}, neither text nor a number`);
  }
  if ('defaultAction' in policy && !ACTIONS.includes(policy.defaultAction as string)) {
    faults.push(`defaultAction is ${shown(policy.defaultAction)}, neither allow nor deny`);
  }
  if (!('rules' in policy)) return faults;
  if (!Array.isArray(policy.rules)) return [...faults, 'rules is not a list'];

  policy.rules.forEach((rule: unknown, index: number) => {
    const name = `rule ${index + 1}`;
    if (!isMapping(rule)) {
      faults.push(`${name} is not a mapping`);
      return;
    }
    for (const key of Object.keys(rule)) {
      if (!RULE_KEYS.includes(key)) faults.push(`${name} has the unknown key ${shown(key)}`);
    }
    if (typeof rule.capability !== 'string' || rule.capability === '') {
      faults.push(`${name} has the capability ${shown(rule.capability)}, which is not text that is not empty`);
    }
    for (const key of ['action', 'effect']) {
      if (key in rule && !ACTIONS.includes(rule[key] as string)) {
        faults.push(`${name} has the ${key} ${shown(rule[key])}, neither allow nor deny`);
      }
    }
    if (!('action' in rule) && !('effect' in rule)) faults.push(`${name} has neither action nor effect`);
    if ('action' in rule && 'effect' in rule) faults.push(`${name} has both action and effect`);
    if ('plugins' in rule) {
      const plugins = rule.plugins;
      const named = Array.isArray(plugins) && plugins.length > 0 && plugins.every((p) => typeof p === 'string' && p !== '');
      if (!named) faults.push(`${name} has the plugins ${shown(plugins)}, which is not a list of at least one plugin name`);
    }
  });
  return faults;
}

/** The faults of every yaml block of `markdown`, each with the page and the block's line. */
function pageFaults(page: string, markdown: string): string[] {
  return yamlBlocks(markdown).flatMap((b) => policyFaults(b.text).map((fault) => `${page}:${b.line} the policy ${fault}`));
}

describe('the policy file checker', () => {
  const md = (body: string, tag = 'yaml') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${body}\n\`\`\`\n`;

  const LOADED = [
    'version: "1.0"',
    'defaultAction: deny',
    'rules:',
    '  - capability: db:read',
    '    action: allow',
    '  - capability: "network:*"',
    '    effect: deny',
    '    plugins:',
    '      - cli',
  ].join('\n');

  it('reads only blocks tagged yaml or yml, with their line and their indent taken off', () => {
    const doc =
      md('a: 1') +
      md('b: 2', 'yml') +
      md('d: 4', 'text') +
      md('e: 5', '') +
      md('{"f": 6}', 'json') +
      '\n- a list item\n\n  ```yaml\n  g:\n    - 7\n  ```\n' +
      '\n````markdown\n```yaml\nnested: 8\n```\n````\n' +
      '\n~~~yaml\nh: 9\n~~~\n';
    expect(yamlBlocks(doc).map((b) => `${b.line} ${b.text}`)).toEqual(['6 a: 1', '13 b: 2', '40 g:\n  - 7', '51 h: 9']);
  });

  it('reads a fence tag in any letter case', () => {
    const doc = md('a: 1', 'YAML') + md('b: 2', 'YML') + md('c: 3', 'Yaml') + md('d: 4', 'yMl') + md('e: 5', 'YAMLISH');
    expect(yamlBlocks(doc).map((b) => `${b.line} ${b.text}`)).toEqual(['6 a: 1', '13 b: 2', '20 c: 3', '27 d: 4']);
    expect(pageFaults('made-up.md', md('agent: my-agent', 'YAML'))).toEqual(['made-up.md:6 the policy has the unknown key "agent"']);
  });

  it('finds no fault in a policy in the form the CLI loads', () => {
    expect(policyFaults(LOADED)).toEqual([]);
    expect(policyFaults('version: 1\nrules: []')).toEqual([]);
    expect(policyFaults('defaultAction: allow')).toEqual([]);
  });

  it('refuses the form the page used to show: an agent key, and capabilities with allow and deny lists', () => {
    const old = [
      'version: "1.0"',
      'agent: my-agent',
      'capabilities:',
      '  allow:',
      '    - db:read',
      '  deny:',
      '    - db:write',
    ].join('\n');
    expect(policyFaults(old)).toEqual(['has the unknown key "agent"', 'has the unknown key "capabilities"']);
  });

  it('names each fault of a top key', () => {
    expect(policyFaults('version: [1]')).toEqual(['version is [1], neither text nor a number']);
    expect(policyFaults('defaultAction: block')).toEqual(['defaultAction is "block", neither allow nor deny']);
    expect(policyFaults('rules:\n  capability: db:read')).toEqual(['rules is not a list']);
    expect(policyFaults('- capability: db:read\n  action: allow')).toEqual(['is not one mapping']);
    expect(policyFaults('just text')).toEqual(['is not one mapping']);
    expect(policyFaults('rules: [')[0]).toMatch(/^does not parse as YAML: /);
  });

  it('names each fault of a rule, with the rule it is in', () => {
    const rules = (...items: string[]) => `rules:\n${items.map((item) => `  - ${item}`).join('\n')}`;
    expect(policyFaults(rules('{capability: "db:read", action: allow, agent: my-agent}'))).toEqual([
      'rule 1 has the unknown key "agent"',
    ]);
    expect(policyFaults(rules('{capability: "db:read", action: allow}', '{capability: "db:write", action: block}'))).toEqual([
      'rule 2 has the action "block", neither allow nor deny',
    ]);
    expect(policyFaults(rules('{capability: "db:read", effect: permit}'))).toEqual([
      'rule 1 has the effect "permit", neither allow nor deny',
    ]);
    expect(policyFaults(rules('{capability: "db:read"}'))).toEqual(['rule 1 has neither action nor effect']);
    expect(policyFaults(rules('{capability: "db:read", action: allow}', '{capability: "db:write", action: deny, effect: deny}'))).toEqual([
      'rule 2 has both action and effect',
    ]);
    expect(policyFaults(rules('{capability: "db:read", action: allow, effect: deny}'))).toEqual(['rule 1 has both action and effect']);
    expect(policyFaults(rules('{capability: "", action: allow}'))).toEqual([
      'rule 1 has the capability "", which is not text that is not empty',
    ]);
    expect(policyFaults(rules('{action: deny}'))).toEqual([
      'rule 1 has the capability undefined, which is not text that is not empty',
    ]);
    expect(policyFaults(rules('{capability: "db:read", action: allow, plugins: []}'))).toEqual([
      'rule 1 has the plugins [], which is not a list of at least one plugin name',
    ]);
    expect(policyFaults(rules('{capability: "db:read", action: allow, plugins: cli}'))).toEqual([
      'rule 1 has the plugins "cli", which is not a list of at least one plugin name',
    ]);
    expect(policyFaults(rules('"db:read"'))).toEqual(['rule 1 is not a mapping']);
  });

  it('reports a fault with the page and the line of its block', () => {
    const doc = md(LOADED) + md('agent: my-agent');
    expect(pageFaults('made-up.md', doc)).toEqual(['made-up.md:21 the policy has the unknown key "agent"']);
  });
});

describe('every policy file the capabilities guide shows is one the CLI loads', () => {
  let markdown = '';

  beforeAll(() => {
    markdown = readFileSync(join(REPO_ROOT, PAGE), 'utf8');
  });

  it('finds policy files to read', () => {
    expect(yamlBlocks(markdown).length).toBeGreaterThan(0);
  });

  it('shows no policy with a key or a value the CLI refuses', () => {
    expect(pageFaults(PAGE, markdown)).toEqual([]);
  });

  it('shows a policy that denies by default, with a rule that allows and a rule that denies', () => {
    const policies = yamlBlocks(markdown).map((b) => load(b.text) as { defaultAction?: string; rules?: { action?: string; effect?: string }[] });
    const first = policies[0];
    expect(first.defaultAction).toBe('deny');
    const actions = (first.rules ?? []).map((rule) => rule.action ?? rule.effect);
    expect(actions).toContain('allow');
    expect(actions).toContain('deny');
  });
});
