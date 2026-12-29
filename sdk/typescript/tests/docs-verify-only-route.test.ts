import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The server has one route that checks a credential another party issued and
 * does nothing else. The API reference states the route, and this test holds
 * the reference to the Go source: the method and path, the fields of the
 * request, and the fields of the response.
 *
 * Read, at test time and without changing them:
 *   - apps/backend/cmd/server/main.go: the function mountCredentialVerifyRoute,
 *     which registers the route, the prefix of the group it is mounted on, and
 *     the handler it is mounted with;
 *   - apps/backend/internal/interfaces/http/handlers/credential_verify_handler.go:
 *     the handler. Its request has no type: the body is the credential, handed
 *     as it arrived to atx.Verify. Its response is the struct
 *     credentialVerdict, or an object with the keys of the handler's fiber.Map.
 *     The struct credentialTrustAnchor holds the fields of the variable that
 *     names the trusted issuers;
 *   - apps/backend/internal/infrastructure/atx/signed_bytes.go and verify.go:
 *     the members of a credential the verifier reads, which are the fields of
 *     the request;
 *   - docs/API.md: the section under the heading "#### METHOD PATH" of the
 *     route.
 *
 * A field is written as its path in the JSON text, `signatures[].keyId`.
 *
 * Judged: the section's heading is the method and path the server registers;
 * the table whose first column is "Member" has one row for each member the
 * verifier reads and no other; the example under "**Response:**" has the
 * fields of credentialVerdict and no other, and the section's prose names each
 * of them; the section names each key of the handler's error body and each
 * status code the handler sets; and each other name the section writes as code
 * in the form of a field is a field of one of those types, or is listed in
 * OTHER_NAMES. A line of Go the reader does not understand fails the test
 * instead of being passed over.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const MAIN = 'apps/backend/cmd/server/main.go';
const HANDLER = 'apps/backend/internal/interfaces/http/handlers/credential_verify_handler.go';
const CREDENTIAL = 'apps/backend/internal/infrastructure/atx/signed_bytes.go';
const VERIFIER = 'apps/backend/internal/infrastructure/atx/verify.go';
const PAGE = 'docs/API.md';
const MOUNT = 'mountCredentialVerifyRoute';

/** Names the section writes as code in the form of a field that are not fields of the route, and what each is. */
const OTHER_NAMES: Readonly<Record<string, string>> = {
  true: 'a value of accepted',
  false: 'a value of accepted',
  revoked: 'a member of the credential that the verifier does not read',
  credential: 'the resource type of the audit log entry',
  info: 'the severity of the forwarded audit log entry',
};

/** The status codes fiber names, for those the handler sets. */
const STATUS_CODES: Readonly<Record<string, string>> = {
  StatusBadRequest: '400',
  StatusUnauthorized: '401',
  StatusForbidden: '403',
  StatusNotFound: '404',
  StatusConflict: '409',
  StatusRequestEntityTooLarge: '413',
  StatusUnprocessableEntity: '422',
  StatusTooManyRequests: '429',
  StatusInternalServerError: '500',
  StatusServiceUnavailable: '503',
};

interface Sources {
  main: string;
  handler: string;
  credential: string;
  verifier: string;
}

const read = (file: string) => readFileSync(join(REPO_ROOT, file), 'utf8');

const sources = (): Sources => ({
  main: read(MAIN),
  handler: read(HANDLER),
  credential: read(CREDENTIAL),
  verifier: read(VERIFIER),
});

const withoutComments = (go: string) => go.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '');

const unique = (names: string[]) => [...new Set(names)];

/** The body of the top-level function or method `name`, read from Go source without its comments. */
function funcBody(go: string, name: string, file: string): string {
  const found = [...withoutComments(go).matchAll(new RegExp(`^func (?:\\([^)]*\\) )?${name}\\(.*\\{\\n([\\s\\S]*?)^\\}`, 'gm'))];
  if (found.length !== 1) throw new Error(`${file} has ${found.length} functions ${name}, not one`);
  return found[0][1];
}

/** The body of the top-level struct `name`. */
function structBody(go: string, name: string, file: string): string {
  const body = new RegExp(`^type ${name} struct \\{\\n([\\s\\S]*?)^\\}`, 'm').exec(withoutComments(go))?.[1];
  if (body === undefined) throw new Error(`no struct ${name} in ${file}`);
  return body;
}

/** The method and path the server registers the route with, and the handler it mounts. */
function registration(main: string): { method: string; path: string; handler: string } {
  const code = withoutComments(main);
  const prefixes = [...code.matchAll(/^\s*v1 := app\.Group\("([^"]+)"\)$/gm)];
  if (prefixes.length !== 1) throw new Error(`${MAIN} makes the group v1 ${prefixes.length} times, not once`);
  const calls = [...code.matchAll(new RegExp(`^\\s*${MOUNT}\\(v1, .*, h\\.(\\w+)\\.(\\w+)\\)$`, 'gm'))];
  if (calls.length !== 1) throw new Error(`${MAIN} calls ${MOUNT} on v1 ${calls.length} times, not once`);
  const made = new RegExp(`^\\s*h\\.${calls[0][1]} = handlers\\.New(\\w+)\\(`, 'm').exec(code);
  if (!made) throw new Error(`${MAIN} does not make h.${calls[0][1]} with a constructor of the handlers package`);

  const body = funcBody(main, MOUNT, MAIN);
  const groups = [...body.matchAll(/^\s*(\w+) := v1\.Group\("([^"]*)"\)$/gm)];
  if (groups.length !== 1) throw new Error(`${MOUNT} makes ${groups.length} groups on v1, not one`);
  const [, group, groupPath] = groups[0];
  const routes = [...body.matchAll(/^\s*(\w+)\.(Get|Post|Put|Patch|Delete|Head|Options|All)\("([^"]*)",.*\bverify\)$/gm)];
  if (routes.length !== 1 || routes[0][1] !== group) {
    throw new Error(`${MOUNT} does not mount verify on one route of the group ${group}`);
  }
  return {
    method: routes[0][2].toUpperCase(),
    path: `${prefixes[0][1]}${groupPath}${routes[0][3]}`,
    handler: `${made[1]}.${calls[0][2]}`,
  };
}

/** The string literals of the Go list `name`. */
function stringList(go: string, name: string, file: string): string[] {
  const list = new RegExp(`^var ${name} = \\[\\]string\\{([^}]*)\\}`, 'm').exec(withoutComments(go))?.[1];
  if (list === undefined) throw new Error(`no list ${name} in ${file}`);
  const items = list.split(',').map((item) => item.trim()).filter(Boolean);
  return items.map((item) => {
    const literal = /^"(\w+)"$/.exec(item);
    if (!literal) throw new Error(`cannot read this item of ${name}: ${item}`);
    return literal[1];
  });
}

/**
 * The fields of the request: the handler takes the body as the credential and
 * hands it to atx.Verify, so they are the members of a credential that
 * verifier reads. The members its signed bytes cover are the two lists
 * membersV10 and membersV11; readCredential reads the others it reads by
 * obj["name"]; a member of a member is read with its path, "scanSummary.hma";
 * and readSignatures reads the members of one signature by obj["name"].
 */
function requestFields(src: Sources): string[] {
  const verify = funcBody(src.handler, 'Verify', HANDLER);
  if (!/^\s*credential := c\.Body\(\)$/m.test(verify) || !/h\.verify\(credential, /.test(verify)) {
    throw new Error(`${HANDLER}: Verify does not hand the request body to the verifier as it arrived`);
  }
  if (!/^\s*verify:\s+atx\.Verify,$/m.test(funcBody(src.handler, 'NewCredentialVerifyHandler', HANDLER))) {
    throw new Error(`${HANDLER}: the verifier of the handler is not atx.Verify`);
  }
  const ownFields = verify.match(/\bc\.(Bind|BodyParser|Query|Queries|Params|FormValue|Cookies)\b/g);
  if (ownFields) throw new Error(`${HANDLER}: Verify reads the request by ${unique(ownFields).join(', ')}, which this test does not read`);

  const readCredential = funcBody(src.credential, 'readCredential', CREDENTIAL);
  const top = unique([
    ...stringList(src.credential, 'membersV10', CREDENTIAL),
    ...stringList(src.credential, 'membersV11', CREDENTIAL),
    ...[...readCredential.matchAll(/\bobj\["(\w+)"\]/g)].map((m) => m[1]),
  ]);
  const nested = unique(
    [...withoutComments(src.credential).matchAll(/\bm\.\w+\(\w+, "(\w+)", "(\w+(?:\.\w+)+)"/g)].map(([call, name, path]) => {
      const [parent, ...rest] = path.split('.');
      if (!top.includes(parent) || rest.join('.') !== name) throw new Error(`cannot read the member of this call: ${call}`);
      return path;
    }),
  );
  const ofSignature = unique([...funcBody(src.verifier, 'readSignatures', VERIFIER).matchAll(/\bobj\["(\w+)"\]/g)].map((m) => m[1]));
  if (!top.includes('signatures') || ofSignature.length === 0) {
    throw new Error(`cannot read the members of a signature from ${CREDENTIAL} and ${VERIFIER}`);
  }
  return [...top, ...nested, ...ofSignature.map((name) => `signatures[].${name}`)];
}

/** The `json` names of the struct `name`, whose fields are each of a plain type. */
function jsonFields(go: string, name: string, file: string): string[] {
  return structBody(go, name, file).split('\n').map((line) => line.trim()).filter(Boolean).map((line) => {
    const field = /^[A-Z]\w*\s+\w+\s+`json:"(\w+)"`$/.exec(line);
    if (!field) throw new Error(`cannot read this field of ${name}: ${line}`);
    return field[1];
  });
}

/** The fields of the verdict, the answer of a check that was made. */
function responseFields(src: Sources): string[] {
  const verify = funcBody(src.handler, 'Verify', HANDLER);
  if (!/^\s*verdict := credentialVerdict\{/m.test(verify) || !/^\s*return c\.JSON\(verdict\)$/m.test(verify)) {
    throw new Error(`${HANDLER}: Verify does not answer with a credentialVerdict`);
  }
  return jsonFields(src.handler, 'credentialVerdict', HANDLER);
}

/** The keys of the objects Verify answers with in place of a verdict, and the status codes it sets. */
function refusal(src: Sources): { fields: string[]; statuses: string[] } {
  const verify = funcBody(src.handler, 'Verify', HANDLER);
  const maps = [...verify.matchAll(/\.JSON\(fiber\.Map\{([\s\S]*?)\}\)/g)].map((m) => m[1]);
  const fields = unique(maps.flatMap((map) => [...map.matchAll(/"(\w+)":/g)].map((m) => m[1])));
  const statuses = unique([...verify.matchAll(/\bfiber\.(Status\w+)\b/g)].map((m) => {
    if (!(m[1] in STATUS_CODES)) throw new Error(`this test does not know the status code of fiber.${m[1]}`);
    return STATUS_CODES[m[1]];
  }));
  return { fields, statuses };
}

/** The fields of the variable that names the trusted issuers: every `json` name of credentialTrustAnchor. */
function anchorFields(src: Sources): string[] {
  const names = [...structBody(src.handler, 'credentialTrustAnchor', HANDLER).matchAll(/`json:"(\w+)"`/g)].map((m) => m[1]);
  if (names.length === 0) throw new Error(`no field of credentialTrustAnchor in ${HANDLER}`);
  return names;
}

/** The text under the heading of the route, up to the next heading of its level or above; undefined without one such heading. */
function sectionOf(page: string, heading: string): string | undefined {
  const lines = page.split('\n');
  const starts = lines.flatMap((line, i) => (line.trim() === heading ? [i] : []));
  if (starts.length !== 1) return undefined;
  const rest = lines.slice(starts[0] + 1);
  const end = rest.findIndex((line) => /^#{1,4} /.test(line));
  return rest.slice(0, end === -1 ? undefined : end).join('\n');
}

/** The first cell of each row of the section's "Member" table. */
function namedMembers(section: string): string[] {
  const lines = section.split('\n');
  const header = lines.findIndex((line) => /^\| Member \|/.test(line));
  if (header === -1) throw new Error('the section has no table with a "Member" column');
  const rows = lines.slice(header + 2);
  const end = rows.findIndex((line) => !line.startsWith('|'));
  return rows.slice(0, end === -1 ? undefined : end).map((row) => {
    const cell = /^\| `([^`]+)` \|/.exec(row);
    if (!cell) throw new Error(`the first cell of this row is not a member: ${row}`);
    return cell[1];
  });
}

/** The keys of the JSON object in the fenced block that follows "**Response:**". */
function exampleFields(section: string): string[] {
  const block = /^\*\*Response:\*\*[^\n]*\n```json\n([\s\S]*?)\n```$/m.exec(section)?.[1];
  if (block === undefined) throw new Error('the section has no json block under "**Response:**"');
  return Object.keys(JSON.parse(block) as Record<string, unknown>);
}

const withoutFences = (section: string) => section.replace(/^```[\s\S]*?^```$/gm, '');

/** Each code span of the section's prose and tables. */
function codeSpans(section: string): string[] {
  return [...withoutFences(section).matchAll(/`([^`\n]+)`/g)].map((m) => m[1]);
}

/** Whether a code span has the form of a field: `accepted`, `signatures[].keyId`. */
const fieldLike = (span: string) => /^[a-z][A-Za-z0-9]*(\[\])?(\.[a-z][A-Za-z0-9]*(\[\])?)*$/.test(span);

/** What the section and the Go source disagree on, one line each. */
function disagreements(src: Sources, page: string): string[] {
  const { method, path } = registration(src.main);
  const heading = `#### ${method} ${path}`;
  const section = sectionOf(page, heading);
  if (section === undefined) return [`${PAGE} does not have one heading "${heading}"`];

  const request = requestFields(src);
  const response = responseFields(src);
  const { fields: errorFields, statuses } = refusal(src);
  const members = namedMembers(section);
  const example = exampleFields(section);
  const spans = codeSpans(section);
  const known = new Set([...request, ...response, ...errorFields, ...anchorFields(src), ...Object.keys(OTHER_NAMES)]);
  return [
    ...request.filter((f) => !members.includes(f)).map((f) => `in the request and not named: ${f}`),
    ...members.filter((f) => !request.includes(f)).map((f) => `named and not in the request: ${f}`),
    ...members.filter((f, i) => members.indexOf(f) !== i).map((f) => `named twice: ${f}`),
    ...response.filter((f) => !example.includes(f) || !spans.includes(f)).map((f) => `in the response and not named: ${f}`),
    ...example.filter((f) => !response.includes(f)).map((f) => `named and not in the response: ${f}`),
    ...errorFields.filter((f) => !spans.includes(f)).map((f) => `in the answer without a verdict and not named: ${f}`),
    ...['200', ...statuses].filter((s) => !spans.includes(s)).map((s) => `a status code of the handler and not named: ${s}`),
    ...unique(spans.filter((s) => fieldLike(s) && !known.has(s) && !members.includes(s))).map((s) => `named and not a field: ${s}`),
  ];
}

describe('the section of docs/API.md on the route that checks a credential another party issued', () => {
  it('is headed by the method and path the server registers, for the handler the test reads', () => {
    expect(registration(read(MAIN))).toEqual({
      method: 'POST',
      path: '/api/v1/credentials/verify',
      handler: 'CredentialVerifyHandler.Verify',
    });
    expect(read(HANDLER)).toMatch(/^func \(h \*CredentialVerifyHandler\) Verify\(c fiber\.Ctx\) error \{$/m);
    expect(sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify')).toBeDefined();
  });

  it('names every field of the request and of the response, and no other', () => {
    expect(disagreements(sources(), read(PAGE))).toEqual([]);
  });

  it('is compared with the fields the Go source has', () => {
    const src = sources();
    expect(responseFields(src)).toEqual(['accepted', 'reason', 'issuerDid', 'agentId']);
    expect(refusal(src)).toEqual({ fields: ['error'], statuses: ['500'] });
    expect(anchorFields(src)).toEqual(['issuerDid', 'keyId', 'algorithm', 'publicKeyHex', 'publicKeys']);
    const request = requestFields(src);
    expect(request).toHaveLength(31);
    expect(request).toEqual(expect.arrayContaining(['atcVersion', 'agentDid', 'scanSummary.oasbLevel', 'signatures[].value']));
  });

  it('writes the variable of the trusted issuers with the fields the server reads', () => {
    const src = sources();
    const section = sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '';
    const examples = codeSpans(section).filter((span) => span.startsWith('[{'));
    expect(examples).toHaveLength(1);
    const [issuer] = JSON.parse(examples[0]) as [Record<string, Record<string, unknown>[]>];
    expect([...Object.keys(issuer), ...Object.keys(issuer.publicKeys[0])].sort()).toEqual(anchorFields(src).sort());
  });

  it('says in the words of the handler what the route does not do', () => {
    expect(read(HANDLER)).toContain('It registers no agent, issues no key');
    const section = sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '';
    expect(section).toContain('It registers no agent, issues no key and signs nobody in');
    expect(section.replace(/\s+/g, ' ')).toContain('the one thing it writes is the audit log entry');
    // The handler holds no store but the audit log, and writes to it once.
    const fields = structBody(read(HANDLER), 'CredentialVerifyHandler', HANDLER);
    expect(fields.match(/\b\w*(Repo|Repository|Service|Store|DB)\b/g)).toBeNull();
    expect(funcBody(read(HANDLER), 'Verify', HANDLER).match(/\bh\.\w+\.\w+\(/g)).toEqual(['h.audit.LogAction(']);
  });

  it('writes each name of OTHER_NAMES, and none is a field', () => {
    const src = sources();
    const spans = codeSpans(sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '');
    const fields = [...requestFields(src), ...responseFields(src), ...refusal(src).fields, ...anchorFields(src)];
    expect(Object.keys(OTHER_NAMES).filter((n) => !spans.includes(n) || fields.includes(n))).toEqual([]);
  });
});

describe('a planted difference', () => {
  const src = sources();
  const page = read(PAGE);
  const plant = (text: string, from: string, to: string) => {
    expect(text.split(from), from).toHaveLength(2);
    return text.replace(from, () => to);
  };

  it('is found when the response has a field the section does not name', () => {
    const handler = plant(src.handler, '\tAgentID   string `json:"agentId"`\n', '\tAgentID   string `json:"agentId"`\n\tDetail    string `json:"detail"`\n');
    expect(disagreements({ ...src, handler }, page)).toEqual(['in the response and not named: detail']);
  });

  it('is found when the request has a member the section does not name', () => {
    const credential = plant(src.credential, '"issuerDid", "issuerChain"}', '"issuerDid", "issuerChain", "jurisdiction"}');
    expect(disagreements({ ...src, credential }, page)).toEqual(['in the request and not named: jurisdiction']);
    const verifier = plant(src.verifier, 'obj["value"].(string)', 'obj["encoding"].(string)');
    expect(disagreements({ ...src, verifier }, page)).toEqual([
      'in the request and not named: signatures[].encoding',
      'named and not in the request: signatures[].value',
    ]);
  });

  it('is found when a field the section names is gone from the section', () => {
    const withoutRow = page.split('\n').filter((line) => !line.startsWith('| `scanSummary.hma` |')).join('\n');
    expect(disagreements(src, withoutRow)).toEqual(['in the request and not named: scanSummary.hma']);
    const withoutKey = plant(page, '  "reason": "UNTRUSTED_ISSUER",\n', '');
    expect(disagreements(src, withoutKey)).toEqual(['in the response and not named: reason']);
    const withoutError = page.split('`error`').join('error');
    expect(disagreements(src, withoutError)).toEqual(['in the answer without a verdict and not named: error']);
  });

  it('is found when the section names a field the types do not have', () => {
    const row = '| `issuerChain` |';
    expect(disagreements(src, plant(page, row, `| \`jurisdiction\` | 1.1 | Optional. A string. |\n${row}`))).toEqual([
      'named and not in the request: jurisdiction',
    ]);
    const key = plant(page, '  "reason": "UNTRUSTED_ISSUER",\n', '  "reason": "UNTRUSTED_ISSUER",\n  "detail": "untrusted issuer",\n');
    expect(disagreements(src, key)).toEqual(['named and not in the response: detail']);
    const prose = plant(page, 'What the route checks:', 'The answer also holds `verifiedAlgorithms`.\n\nWhat the route checks:');
    expect(disagreements(src, prose)).toEqual(['named and not a field: verifiedAlgorithms']);
  });

  it('is found when the server registers another method or path', () => {
    const method = plant(src.main, 'credentials.Post("/verify", ', 'credentials.Put("/verify", ');
    expect(disagreements({ ...src, main: method }, page)).toEqual([
      'docs/API.md does not have one heading "#### PUT /api/v1/credentials/verify"',
    ]);
    const path = plant(src.main, 'credentials := v1.Group("/credentials")', 'credentials := v1.Group("/attestations")');
    expect(disagreements({ ...src, main: path }, page)).toEqual([
      'docs/API.md does not have one heading "#### POST /api/v1/attestations/verify"',
    ]);
    const heading = plant(page, '#### POST /api/v1/credentials/verify', '#### POST /api/v1/credentials/check');
    expect(disagreements(src, heading)).toEqual(['docs/API.md does not have one heading "#### POST /api/v1/credentials/verify"']);
  });

  it('is found when the handler sets a status code the section does not name', () => {
    const handler = plant(src.handler, 'c.Status(fiber.StatusInternalServerError)', 'c.Status(fiber.StatusServiceUnavailable)');
    expect(disagreements({ ...src, handler }, page)).toEqual(['a status code of the handler and not named: 503']);
  });

  it('is not passed over when the Go source cannot be read', () => {
    const embedded = plant(src.handler, 'type credentialVerdict struct {\n', 'type credentialVerdict struct {\n\tatx.Result\n');
    expect(() => disagreements({ ...src, handler: embedded }, page)).toThrow('cannot read this field of credentialVerdict: atx.Result');
    const wrapped = plant(src.handler, '\tcredential := c.Body()\n', '\tcredential := []byte(c.Query("credential"))\n');
    expect(() => disagreements({ ...src, handler: wrapped }, page)).toThrow('Verify does not hand the request body to the verifier');
  });
});
