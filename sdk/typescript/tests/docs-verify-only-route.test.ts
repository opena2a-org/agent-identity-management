import { describe, it, expect } from 'vitest';
import { readFileSync, readdirSync } from 'fs';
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
 *   - apps/backend/internal/interfaces/http/middleware (its files that are not
 *     tests): the handlers mountCredentialVerifyRoute puts before the route's
 *     handler, and each function of the package they reach. Each answer they
 *     set, `c.Status(fiber.StatusX).JSON(fiber.Map{...})`, is a refusal of
 *     the route: its status code and the members of its body;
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
 *
 * Judged of the refusals: the table whose first column is "Status" has a row
 * for each status code the route refuses with and no other; for a status code
 * outside ONE_ROW it has one row for each `error` the source answers with,
 * and the row states that `error` and each other member of the body with its
 * value; the section names each member of a refusal's body; it does not say
 * the body is one field while a refusal holds more; and the sentence on the
 * requests refused before the check lists the status codes the middleware
 * sets.
 *
 * Judged of what a call stores: the paragraph that begins "Verify-only means"
 * says the verdict is stored, and names the keys of the metadata the handler
 * hands to its audit log and no other field, while the handler hands one; the
 * sentence on the entry's metadata lists the same keys; the paragraph says the
 * credential is not stored, while the handler hands the request body to
 * nothing but the verifier; and each SQL write of the middleware before the
 * handler is stated in the paragraph by its sentence of GATE_WRITES.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const MAIN = 'apps/backend/cmd/server/main.go';
const HANDLER = 'apps/backend/internal/interfaces/http/handlers/credential_verify_handler.go';
const CREDENTIAL = 'apps/backend/internal/infrastructure/atx/signed_bytes.go';
const VERIFIER = 'apps/backend/internal/infrastructure/atx/verify.go';
const MIDDLEWARE = 'apps/backend/internal/interfaces/http/middleware';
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

/**
 * The status codes the table gives in one row, without the `error` of each
 * answer, and why. For any other status code the table has a row for each
 * `error` the source answers with.
 */
const ONE_ROW: Readonly<Record<string, string>> = {
  '401': 'each is a request without credentials the server accepts, and the caller does the same about each: signs in',
  '429': 'the limiter has one answer',
};

/**
 * The SQL writes of the middleware before the handler, and the words of the
 * paragraph on verify-only that state each. A write outside this list fails
 * the test until the paragraph states it.
 */
const GATE_WRITES: Readonly<Record<string, string>> = {
  'UPDATE api_keys SET last_used_at': 'A call made with an API key also sets the time that key was last used',
};

interface Sources {
  main: string;
  handler: string;
  credential: string;
  verifier: string;
  /** The files of the middleware package that are not tests, by name. */
  middleware: Readonly<Record<string, string>>;
}

const read = (file: string) => readFileSync(join(REPO_ROOT, file), 'utf8');

function middlewareSources(): Record<string, string> {
  const files = readdirSync(join(REPO_ROOT, MIDDLEWARE)).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).sort();
  return Object.fromEntries(files.map((f) => [f, read(`${MIDDLEWARE}/${f}`)]));
}

const sources = (): Sources => ({
  main: read(MAIN),
  handler: read(HANDLER),
  credential: read(CREDENTIAL),
  verifier: read(VERIFIER),
  middleware: middlewareSources(),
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

/** One answer the route gives in place of a verdict: its status code, the members of its body, and the function that sets it. */
interface Refusal {
  status: string;
  body: Readonly<Record<string, string>>;
  where: string;
}

/**
 * The answers a function body sets, each `c.Status(fiber.StatusX).JSON(fiber.Map{...})`
 * whose members are string literals or constants of `constants`. A status code
 * the body names in another form fails the reading.
 */
function answersOf(body: string, where: string, constants: ReadonlyMap<string, string>): Refusal[] {
  const found = [...body.matchAll(/\bc\.Status\(fiber\.(Status\w+)\)\.JSON\(fiber\.Map\{([\s\S]*?)\}\)/g)];
  const named = body.match(/\bfiber\.Status\w+\b/g) ?? [];
  if (named.length !== found.length) {
    throw new Error(`${where} names ${named.length} status codes, and ${found.length} of them in an answer this test reads`);
  }
  return found.map(([, name, map]) => {
    if (!(name in STATUS_CODES)) throw new Error(`this test does not know the status code of fiber.${name}`);
    const refusalBody: Record<string, string> = {};
    const member = /\s*"(\w+)":\s*("(?:[^"\\]|\\.)*"|[A-Za-z_]\w*)\s*(?:,|$)/y;
    let at = 0;
    for (let m = member.exec(map); m; m = member.exec(map)) {
      at = member.lastIndex;
      const value = m[2].startsWith('"') ? (JSON.parse(m[2]) as string) : constants.get(m[2]);
      if (value === undefined) throw new Error(`${where}: ${m[2]} is not a string constant of the package`);
      refusalBody[m[1]] = value;
    }
    if (map.slice(at).trim() !== '' || !('error' in refusalBody)) {
      throw new Error(`cannot read the body of this answer of ${where}: ${map.trim()}`);
    }
    return { status: STATUS_CODES[name], body: refusalBody, where };
  });
}

/** The handlers of the middleware package that mountCredentialVerifyRoute puts before the route's handler, in order. */
function gates(main: string): string[] {
  const names: string[] = [];
  for (const line of funcBody(main, MOUNT, MAIN).split('\n').map((l) => l.trim()).filter(Boolean)) {
    if (/^\w+ := v1\.Group\("[^"]*"\)$/.test(line)) continue;
    const used = /^\w+\.Use\(middleware\.(\w+)\(\w*\)\)$/.exec(line);
    const routed = /^\w+\.\w+\("[^"]*", ((?:middleware\.\w+\(\w*\), )*)verify\)$/.exec(line);
    if (used) names.push(used[1]);
    else if (routed) names.push(...[...routed[1].matchAll(/middleware\.(\w+)\(/g)].map((m) => m[1]));
    else throw new Error(`cannot read this line of ${MOUNT}: ${line}`);
  }
  return names;
}

/**
 * The answers of the middleware before the handler: those of each handler of
 * gates, and of each function of the middleware package one of them names,
 * and so on. A function is followed whether the route's requests reach it or
 * not, so the list can hold an answer the route never gives, and never lacks
 * one it does.
 */
function gateRefusals(src: Sources): Refusal[] {
  const { reached, constants } = gateFuncs(src);
  return reached.flatMap((func) => answersOf(func.body, `${func.file}: ${func.name}`, constants));
}

/**
 * The functions gateRefusals reads, each with its file and body, and the
 * string constants of the middleware package.
 */
function gateFuncs(src: Sources): { reached: { name: string; file: string; body: string }[]; constants: Map<string, string> } {
  const funcs = new Map<string, { file: string; body: string }>();
  const constants = new Map<string, string>();
  for (const [file, go] of Object.entries(src.middleware)) {
    const code = withoutComments(go);
    const read = [...code.matchAll(/^func ([A-Za-z_]\w*)\(.*\{\n([\s\S]*?)^\}/gm)];
    const declared = code.match(/^func [A-Za-z_]/gm) ?? [];
    if (read.length !== declared.length) throw new Error(`${MIDDLEWARE}/${file} has ${declared.length} functions, and this test reads ${read.length}`);
    for (const [, name, body] of read) {
      if (funcs.has(name)) throw new Error(`${MIDDLEWARE} has two functions ${name}`);
      funcs.set(name, { file, body });
    }
    for (const [, name, value] of code.matchAll(/^const (\w+) = ("(?:[^"\\]|\\.)*")$/gm)) constants.set(name, JSON.parse(value) as string);
  }
  const reached = new Set<string>();
  const queue = gates(src.main);
  for (let name = queue.shift(); name !== undefined; name = queue.shift()) {
    if (reached.has(name)) continue;
    const func = funcs.get(name);
    if (!func) throw new Error(`no function ${name} in ${MIDDLEWARE}`);
    reached.add(name);
    for (const [, other] of func.body.matchAll(/(?<![.\w])([A-Za-z_]\w*)\b/g)) {
      if (funcs.has(other) && !reached.has(other)) queue.push(other);
    }
  }
  return { reached: [...reached].map((name) => ({ name, ...funcs.get(name)! })), constants };
}

/** The SQL writes in the functions of gateFuncs, each as far as its table, and the column of an UPDATE. */
function gateWrites(src: Sources): string[] {
  const bodies = gateFuncs(src).reached.map((func) => func.body);
  return unique(bodies.flatMap((body) => body.match(/\b(UPDATE \w+ SET \w+|INSERT INTO \w+|DELETE FROM \w+)\b/g) ?? []));
}

/**
 * What the handler hands to its audit log: the keys of the metadata, and
 * whether the request body is among the arguments or the metadata's values.
 * No call of the audit log gives no keys.
 */
function stored(src: Sources): { metadata: string[]; credential: boolean } {
  const verify = funcBody(src.handler, 'Verify', HANDLER);
  const calls = [...verify.matchAll(/\bh\.audit\.\w+\(([\s\S]*?)\); err != nil \{/g)].map((m) => m[1]);
  if (calls.length !== (verify.match(/\bh\.audit\./g) ?? []).length || calls.length > 1) {
    throw new Error('cannot read how Verify calls its audit log');
  }
  if (calls.length === 0) return { metadata: [], credential: false };
  const args = calls[0].split(',').map((arg) => arg.trim());
  if (args[args.length - 1] !== 'metadata') throw new Error(`the last argument of the audit log's call is not metadata: ${calls[0]}`);
  const map = /^\tmetadata := map\[string\]interface\{\}\{\n([\s\S]*?)^\t\}$/m.exec(verify)?.[1];
  if (map === undefined || (verify.match(/\bmetadata\b/g) ?? []).length !== 2) throw new Error('cannot read the metadata Verify hands to its audit log');
  const entries = map.split('\n').map((line) => line.trim()).filter(Boolean).map((line) => {
    const entry = /^"(\w+)":\s*(.+),$/.exec(line);
    if (!entry) throw new Error(`cannot read this line of the metadata: ${line}`);
    return { key: entry[1], value: entry[2] };
  });
  const body = /^\t(\w+) := c\.Body\(\)$/m.exec(verify)?.[1];
  if (body === undefined) throw new Error('Verify does not read the request body into a variable');
  const holdsBody = (go: string) => new RegExp(`\\b${body}\\b|\\bc\\.Body(Raw)?\\(`).test(go);
  return {
    metadata: entries.map((entry) => entry.key),
    credential: args.slice(0, -1).some(holdsBody) || entries.some((entry) => holdsBody(entry.value)),
  };
}

/** What the section says a call stores and what the handler and the middleware before it store disagree on, one line each. */
function storedDisagreements(src: Sources, section: string): string[] {
  const paragraphs = withoutFences(section).split(/\n\s*\n/).map((p) => p.replace(/\s+/g, ' ').trim());
  const meaning = paragraphs.filter((p) => p.startsWith('Verify-only means'));
  if (meaning.length !== 1) return [`the section has ${meaning.length} paragraphs that begin "Verify-only means", not one`];
  const [paragraph] = meaning;
  const { metadata, credential } = stored(src);
  const found: string[] = [];

  const denied = /\bstores (neither|nothing|no verdict)\b|\bnor the verdict\b|\b(does not|never) stores? the verdict\b|\bverdict is not stored\b/.test(paragraph);
  const affirmed = /\bIt stores the verdict\b/.test(paragraph);
  if (metadata.length > 0 && (denied || !affirmed)) {
    found.push(`does not say the verdict is stored, and the handler hands it to its audit log: ${metadata.join(', ')}`);
  }
  if (metadata.length === 0 && affirmed) found.push('says the verdict is stored, and the handler hands nothing to its audit log');
  const named = codeSpans(paragraph).filter(fieldLike);
  found.push(
    ...metadata.filter((key) => !named.includes(key)).map((key) => `stored in the audit log entry and not named where the section says what a call stores: ${key}`),
    ...named.filter((key) => !metadata.includes(key)).map((key) => `named where the section says what a call stores and not stored in the audit log entry: ${key}`),
  );
  const entry = /Its metadata is the answer's \w+ members \(([^)]*)\)/.exec(section.replace(/\s+/g, ' '));
  const listed = entry ? codeSpans(entry[1]) : [];
  if (listed.join(' ') !== metadata.join(' ')) {
    found.push(`the metadata of the audit log entry is listed as ${listed.join(', ')}, and the handler hands ${metadata.join(', ')}`);
  }

  const kept = /\bIt does not store the credential\b/.test(paragraph);
  if (credential && kept) found.push('says the credential is not stored, and the handler hands the request body to its audit log');
  if (!credential && !kept) found.push('does not say the credential is not stored, and the handler hands the request body to the verifier alone');

  const writes = gateWrites(src);
  for (const write of writes) {
    if (!(write in GATE_WRITES)) found.push(`the middleware before the handler writes "${write}", and this test knows no sentence that states it`);
    else if (!paragraph.includes(GATE_WRITES[write])) found.push(`the middleware before the handler writes "${write}", and the section does not say: ${GATE_WRITES[write]}`);
  }
  for (const [write, sentence] of Object.entries(GATE_WRITES)) {
    if (!writes.includes(write) && paragraph.includes(sentence)) found.push(`says "${sentence}", and the middleware before the handler has no "${write}"`);
  }
  return found;
}

/** Every answer the route gives in place of a verdict: the middleware's, then the handler's own. */
function routeRefusals(src: Sources): Refusal[] {
  return [...gateRefusals(src), ...answersOf(funcBody(src.handler, 'Verify', HANDLER), `${HANDLER}: Verify`, new Map())];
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

/** The rows of the section's "Status" table: the status code of the first cell, and the second cell. */
function statusRows(section: string): { status: string; when: string }[] {
  const lines = section.split('\n');
  const header = lines.findIndex((line) => /^\| Status \|/.test(line));
  if (header === -1) throw new Error('the section has no table with a "Status" column');
  const rows = lines.slice(header + 2);
  const end = rows.findIndex((line) => !line.startsWith('|'));
  return rows.slice(0, end === -1 ? undefined : end).map((row) => {
    const cells = /^\| `(\d{3})` \| (.*) \|$/.exec(row);
    if (!cells) throw new Error(`this row is not a status code and when it is answered: ${row}`);
    return { status: cells[1], when: cells[2] };
  });
}

/** What the section's "Status" table and prose and the refusals of the source disagree on, one line each. */
function refusalDisagreements(src: Sources, section: string): string[] {
  const refusals = routeRefusals(src);
  const rows = statusRows(section);
  const answered = unique(refusals.map((r) => r.status));
  const found: string[] = [
    ...answered.filter((s) => !rows.some((row) => row.status === s)).map((s) => `a status code the route refuses with and without a row: ${s}`),
    ...unique(rows.map((row) => row.status)).filter((s) => !answered.includes(s)).map((s) => `a row and not a status code the route refuses with: ${s}`),
  ];
  for (const status of answered) {
    const rowsOf = rows.filter((row) => row.status === status);
    if (rowsOf.length === 0) continue;
    const errors = unique(refusals.filter((r) => r.status === status).map((r) => r.body.error));
    const causes = status in ONE_ROW ? 1 : errors.length;
    if (rowsOf.length !== causes) found.push(`the table has ${rowsOf.length} rows for ${status}, and the route answers it for ${causes} causes`);
    if (status in ONE_ROW) continue;
    for (const error of errors) {
      const stating = rowsOf.filter((row) => codeSpans(row.when).includes(error));
      if (stating.length !== 1) {
        found.push(`the ${status} "${error}" is stated by ${stating.length} rows of the table, not one`);
        continue;
      }
      const stated = codeSpans(stating[0].when);
      for (const refusal of refusals.filter((r) => r.status === status && r.body.error === error)) {
        for (const [name, value] of Object.entries(refusal.body)) {
          if (name !== 'error' && !(stated.includes(name) && stated.includes(value))) {
            found.push(`the row of the ${status} "${error}" does not state ${name}: ${value}`);
          }
        }
      }
    }
  }
  const prose = section.replace(/\s+/g, ' ');
  const larger = refusals.find((r) => Object.keys(r.body).length > 1);
  if (larger && /\bbody is one field\b/.test(prose)) {
    found.push(`says the body of a refusal is one field, and the ${larger.status} "${larger.body.error}" holds ${Object.keys(larger.body).join(', ')}`);
  }
  const before = /A request refused before the check \(([^)]*)\) writes no entry/.exec(prose);
  const gateStatuses = unique(gateRefusals(src).map((r) => r.status)).sort();
  const listed = before ? [...before[1].matchAll(/`(\d{3})`/g)].map((m) => m[1]).sort() : [];
  if (listed.join(' ') !== gateStatuses.join(' ')) {
    found.push(`the requests refused before the check are listed as ${listed.join(', ')}, and the middleware answers ${gateStatuses.join(', ')}`);
  }
  return found;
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
  const { fields: ownErrorFields, statuses } = refusal(src);
  const bodies = routeRefusals(src).map((r) => r.body);
  const errorFields = unique([...ownErrorFields, ...bodies.flatMap((body) => Object.keys(body))]);
  const errorValues = bodies.flatMap((body) => Object.entries(body).filter(([name]) => name !== 'error').map(([, value]) => value));
  const members = namedMembers(section);
  const example = exampleFields(section);
  const spans = codeSpans(section);
  const known = new Set([...request, ...response, ...errorFields, ...errorValues, ...anchorFields(src), ...Object.keys(OTHER_NAMES)]);
  return [
    ...request.filter((f) => !members.includes(f)).map((f) => `in the request and not named: ${f}`),
    ...members.filter((f) => !request.includes(f)).map((f) => `named and not in the request: ${f}`),
    ...members.filter((f, i) => members.indexOf(f) !== i).map((f) => `named twice: ${f}`),
    ...response.filter((f) => !example.includes(f) || !spans.includes(f)).map((f) => `in the response and not named: ${f}`),
    ...example.filter((f) => !response.includes(f)).map((f) => `named and not in the response: ${f}`),
    ...errorFields.filter((f) => !spans.includes(f)).map((f) => `in the answer without a verdict and not named: ${f}`),
    ...['200', ...statuses].filter((s) => !spans.includes(s)).map((s) => `a status code of the handler and not named: ${s}`),
    ...refusalDisagreements(src, section),
    ...storedDisagreements(src, section),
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

  it('is compared with the refusals the route\'s middleware and handler set', () => {
    const src = sources();
    expect(gates(src.main)).toEqual(['RateLimitMiddleware', 'OptionalAPIKeyMiddleware', 'AuthMiddleware', 'MemberOrAPIKeyMiddleware']);
    const refusals = routeRefusals(src);
    expect(unique(refusals.map((r) => r.status)).sort()).toEqual(['401', '403', '429', '500', '503']);
    expect(refusals.filter((r) => r.status === '403').map((r) => [r.where, r.body])).toEqual([
      ['admin.go: MemberOrAPIKeyMiddleware', { error: 'Member access required (viewers cannot perform this action)' }],
      ['sdk_token_routes.go: refuseSDKToken', { error: 'This route does not accept an access token from an SDK credential; sign in to use it' }],
      [
        'password_change.go: PasswordChangeRequired',
        { error: "The account's password must be changed first: POST /api/v1/auth/change-password", code: 'passwordChangeRequired' },
      ],
    ]);
    expect(refusals.filter((r) => r.status === '503').map((r) => [r.where, r.body])).toEqual([
      ['password_change.go: sessionStateRefusal', { error: 'The account could not be read; try again' }],
    ]);
    expect(refusals.filter((r) => r.status === '500').map((r) => r.body)).toEqual([{ error: 'The check could not be recorded' }]);
    // The route is outside the two tables that would turn the 403 of an SDK credential's token into another answer.
    for (const file of ['sdk_token_routes.go', 'credential_route_refusal.go']) {
      expect(withoutComments(src.middleware[file])).not.toContain('"/api/v1/credentials/verify"');
    }
  });

  it('gives each cause of a 403 a row, and the 503 one', () => {
    const rows = statusRows(sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '');
    expect(rows.map((row) => row.status)).toEqual(['401', '403', '403', '403', '429', '500', '503']);
    expect(refusalDisagreements(sources(), sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '')).toEqual([]);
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
    expect(section.replace(/\s+/g, ' ')).toContain('that entry is the one thing the handler writes');
    // The handler holds no store but the audit log, and writes to it once.
    const fields = structBody(read(HANDLER), 'CredentialVerifyHandler', HANDLER);
    expect(fields.match(/\b\w*(Repo|Repository|Service|Store|DB)\b/g)).toBeNull();
    expect(funcBody(read(HANDLER), 'Verify', HANDLER).match(/\bh\.\w+\.\w+\(/g)).toEqual(['h.audit.LogAction(']);
  });

  it('says what a call stores as the handler stores it: the verdict in the audit log entry, and not the credential', () => {
    const src = sources();
    expect(stored(src)).toEqual({ metadata: ['accepted', 'reason', 'issuerDid', 'agentId'], credential: false });
    expect(stored(src).metadata).toEqual(responseFields(src));
    expect(gateWrites(src)).toEqual(['UPDATE api_keys SET last_used_at']);
    expect(storedDisagreements(src, sectionOf(read(PAGE), '#### POST /api/v1/credentials/verify') ?? '')).toEqual([]);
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
    const handler = plant(src.handler, 'c.Status(fiber.StatusInternalServerError)', 'c.Status(fiber.StatusConflict)');
    expect(disagreements({ ...src, handler }, page)).toEqual([
      'a status code of the handler and not named: 409',
      'a status code the route refuses with and without a row: 409',
      'a row and not a status code the route refuses with: 500',
    ]);
  });

  const SDK_403 = 'This route does not accept an access token from an SDK credential; sign in to use it';
  const PASSWORD_403 = "The account's password must be changed first: POST /api/v1/auth/change-password";
  const withoutRow = (text: string, has: string) => {
    const lines = text.split('\n');
    expect(lines.filter((line) => line.startsWith('|') && line.includes(has)), has).toHaveLength(1);
    return lines.filter((line) => !(line.startsWith('|') && line.includes(has))).join('\n');
  };
  const withMiddleware = (file: string, from: string, to: string): Sources => ({
    ...src,
    middleware: { ...src.middleware, [file]: plant(src.middleware[file], from, to) },
  });

  it('is found when the table lacks a cause of the 403', () => {
    expect(disagreements(src, withoutRow(page, SDK_403))).toEqual([
      'the table has 2 rows for 403, and the route answers it for 3 causes',
      `the 403 "${SDK_403}" is stated by 0 rows of the table, not one`,
    ]);
    expect(disagreements(src, withoutRow(page, PASSWORD_403))).toEqual([
      'the table has 2 rows for 403, and the route answers it for 3 causes',
      `the 403 "${PASSWORD_403}" is stated by 0 rows of the table, not one`,
    ]);
    const another = withMiddleware(
      'admin.go',
      '// MemberOrAgentMiddleware admits',
      'func alsoRefused(c fiber.Ctx) error {\n\treturn c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Not on this plan"})\n}\n\n// MemberOrAgentMiddleware admits',
    );
    expect(disagreements(another, page)).toEqual([]);
    const reached = {
      ...another,
      middleware: {
        ...another.middleware,
        'password_change.go': plant(another.middleware['password_change.go'], '\tif state.Deactivated {\n', '\tif state.Suspended {\n\t\treturn nil, true, alsoRefused(c)\n\t}\n\tif state.Deactivated {\n'),
      },
    };
    expect(disagreements(reached, page)).toEqual([
      'the table has 3 rows for 403, and the route answers it for 4 causes',
      'the 403 "Not on this plan" is stated by 0 rows of the table, not one',
    ]);
  });

  it('is found when the table lacks the 503, or the middleware sets a status code the table does not have', () => {
    expect(disagreements(src, withoutRow(page, 'The account could not be read; try again'))).toEqual([
      'a status code the route refuses with and without a row: 503',
    ]);
    const before = plant(page, '(`401`, `403`, `429`, `503`) writes no entry', '(`401`, `403`, `429`) writes no entry');
    expect(disagreements(src, before)).toEqual([
      'the requests refused before the check are listed as 401, 403, 429, and the middleware answers 401, 403, 429, 503',
    ]);
    const conflict = withMiddleware('password_change.go', 'c.Status(fiber.StatusServiceUnavailable)', 'c.Status(fiber.StatusConflict)');
    expect(disagreements(conflict, page)).toEqual([
      'a status code the route refuses with and without a row: 409',
      'a row and not a status code the route refuses with: 503',
      'the requests refused before the check are listed as 401, 403, 429, 503, and the middleware answers 401, 403, 409, 429',
    ]);
  });

  it('is found when a refusal holds a member the section does not name, or the section says its body is one field', () => {
    const unnamed = page.split('`code`').join('code');
    expect(disagreements(src, unnamed)).toEqual([
      'in the answer without a verdict and not named: code',
      `the row of the 403 "${PASSWORD_403}" does not state code: passwordChangeRequired`,
    ]);
    const oneField = plant(page, 'Its body holds `error`, a sentence', 'Its body is one field, `error`, a sentence');
    expect(disagreements(src, oneField)).toEqual([
      `says the body of a refusal is one field, and the 403 "${PASSWORD_403}" holds error, code`,
    ]);
    const more = withMiddleware('password_change.go', '\t\t"code":  PasswordChangeRequiredCode,\n', '\t\t"code":  PasswordChangeRequiredCode,\n\t\t"route": "changePassword",\n');
    expect(disagreements(more, page)).toEqual([
      'in the answer without a verdict and not named: route',
      `the row of the 403 "${PASSWORD_403}" does not state route: changePassword`,
    ]);
  });

  const MEANING_FROM = 'It does\nnot store the credential. It stores the verdict in one place, the audit log entry described below, whose metadata is\n';

  it('is found when the section says the verdict is not stored, or lists other members of the entry than the handler stores', () => {
    const neither = plant(page, MEANING_FROM, 'It stores\nneither the credential nor the verdict, and the one thing it writes is the audit log entry described below, whose metadata is\n');
    expect(disagreements(src, neither)).toEqual([
      'does not say the verdict is stored, and the handler hands it to its audit log: accepted, reason, issuerDid, agentId',
      'does not say the credential is not stored, and the handler hands the request body to the verifier alone',
    ]);
    const fewer = plant(page, 'the answer\'s four members (`accepted`, `reason`, `issuerDid`, `agentId`); that entry', 'three of the answer\'s members (`accepted`, `reason`, `issuerDid`); that entry');
    expect(disagreements(src, fewer)).toEqual(['stored in the audit log entry and not named where the section says what a call stores: agentId']);
    const entry = plant(page, 'four members (`accepted`, `reason`, `issuerDid`, `agentId`) and nothing else', 'four members (`accepted`, `reason`, `issuerDid`) and nothing else');
    expect(disagreements(src, entry)).toEqual([
      'the metadata of the audit log entry is listed as accepted, reason, issuerDid, and the handler hands accepted, reason, issuerDid, agentId',
    ]);
    const gone = page.split('\n\n').filter((p) => !p.startsWith('Verify-only means')).join('\n\n');
    expect(disagreements(src, gone)).toEqual(['the section has 0 paragraphs that begin "Verify-only means", not one']);
  });

  it('is found when the handler stores something else than the section says', () => {
    const more = plant(src.handler, '\t\t"agentId":   verdict.AgentID,\n', '\t\t"agentId":   verdict.AgentID,\n\t\t"anchors":   len(h.anchors.Issuers),\n');
    expect(disagreements({ ...src, handler: more }, page)).toEqual([
      'stored in the audit log entry and not named where the section says what a call stores: anchors',
      'the metadata of the audit log entry is listed as accepted, reason, issuerDid, agentId, and the handler hands accepted, reason, issuerDid, agentId, anchors',
    ]);
    const fewer = plant(src.handler, '\t\t"agentId":   verdict.AgentID,\n', '');
    expect(disagreements({ ...src, handler: fewer }, page)).toEqual([
      'named where the section says what a call stores and not stored in the audit log entry: agentId',
      'the metadata of the audit log entry is listed as accepted, reason, issuerDid, agentId, and the handler hands accepted, reason, issuerDid',
    ]);
    const body = plant(src.handler, '\t\t"agentId":   verdict.AgentID,\n', '\t\t"agentId":   verdict.AgentID,\n\t\t"text":      string(credential),\n');
    expect(disagreements({ ...src, handler: body }, page)).toEqual([
      'stored in the audit log entry and not named where the section says what a call stores: text',
      'the metadata of the audit log entry is listed as accepted, reason, issuerDid, agentId, and the handler hands accepted, reason, issuerDid, agentId, text',
      'says the credential is not stored, and the handler hands the request body to its audit log',
    ]);
    const unread = plant(src.handler, 'c.IP(), c.Get("User-Agent"), metadata); err != nil {', 'c.IP(), c.Get("User-Agent"), auditMetadata(verdict)); err != nil {');
    expect(() => disagreements({ ...src, handler: unread }, page)).toThrow("the last argument of the audit log's call is not metadata");
  });

  it('is found when the middleware before the handler writes something the section does not state', () => {
    const lastUse = 'A call made with an API key also sets the time that key was last used, as on every route that takes an API\nkey. ';
    expect(disagreements(src, plant(page, lastUse, ''))).toEqual([
      'the middleware before the handler writes "UPDATE api_keys SET last_used_at", and the section does not say: A call made with an API key also sets the time that key was last used',
    ]);
    const counted = withMiddleware('admin.go', 'func MemberOrAPIKeyMiddleware() fiber.Handler {\n', 'func MemberOrAPIKeyMiddleware() fiber.Handler {\n\tconst count = `INSERT INTO credential_checks (user_id) VALUES ($1)`\n');
    expect(disagreements(counted, page)).toEqual([
      'the middleware before the handler writes "INSERT INTO credential_checks", and this test knows no sentence that states it',
    ]);
    const unused = {
      ...src,
      middleware: { ...src.middleware, 'api_key.go': src.middleware['api_key.go'].split('UPDATE api_keys SET last_used_at = NOW()').join('SELECT last_used_at FROM api_keys') },
    };
    expect(disagreements(unused, page)).toEqual([
      'says "A call made with an API key also sets the time that key was last used", and the middleware before the handler has no "UPDATE api_keys SET last_used_at"',
    ]);
  });

  it('is not passed over when an answer of the middleware cannot be read', () => {
    const sent = withMiddleware('password_change.go', 'c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{', 'c.Status(fiber.StatusServiceUnavailable).JSON(map[string]string{');
    expect(() => disagreements(sent, page)).toThrow('password_change.go: sessionStateRefusal names 4 status codes, and 3 of them in an answer this test reads');
    const computed = withMiddleware('sdk_token_routes.go', 'fiber.Map{"error": SDKTokenRefusalMessage}', 'fiber.Map{"error": refusalMessage(c)}');
    expect(() => disagreements(computed, page)).toThrow('cannot read the body of this answer of sdk_token_routes.go: refuseSDKToken');
    const mounted = plant(src.main, '\tcredentials.Use(middleware.AuthMiddleware(jwtService))\n', '\tcredentials.Use(sessionOf(jwtService))\n');
    expect(() => disagreements({ ...src, main: mounted }, page)).toThrow('cannot read this line of mountCredentialVerifyRoute: credentials.Use(sessionOf(jwtService))');
  });

  it('is not passed over when the Go source cannot be read', () => {
    const embedded = plant(src.handler, 'type credentialVerdict struct {\n', 'type credentialVerdict struct {\n\tatx.Result\n');
    expect(() => disagreements({ ...src, handler: embedded }, page)).toThrow('cannot read this field of credentialVerdict: atx.Result');
    const wrapped = plant(src.handler, '\tcredential := c.Body()\n', '\tcredential := []byte(c.Query("credential"))\n');
    expect(() => disagreements({ ...src, handler: wrapped }, page)).toThrow('Verify does not hand the request body to the verifier');
  });
});
