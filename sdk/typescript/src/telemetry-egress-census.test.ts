import { describe, it, expect } from 'vitest';
import { readFileSync, readdirSync, statSync } from 'fs';
import { join, relative } from 'path';

/**
 * Every module that sends data to the OpenA2A registry, and whether the master
 * opt-out reaches it.
 *
 * This pins the CLASS, not an instance. Two consent defects in this SDK were the
 * same shape: a channel was added, it POSTed to the registry, and nobody wired it
 * to the opt-out — while the user-facing text kept promising the opt-out covered
 * everything. Per-channel tests cannot catch that, because the failure is a
 * channel nobody wrote a test for. The only thing that catches it is enumerating
 * the channels from the source and asserting the set.
 *
 * The sweep that found the third channel missed the fourth by scoping its grep to
 * `src/arp/`. This test reads the whole of `src/` for that reason.
 *
 * If this test fails because you added a channel: wire it to `isOptedOut()`, or
 * add it to EXCLUDED with the reason and the user-facing text that discloses it.
 * Do not widen the matcher.
 */

const SRC = join(__dirname);
const REGISTRY_HOST = 'api.oa2a.org';

/**
 * Channels deliberately outside the ARP master opt-out.
 *
 * Listing one here is a claim that its exclusion is disclosed to the user. Both
 * README.md and the first-run disclosure state that the causal-denial relay has
 * its own switch, that this opt-out does not switch it off, and that while the
 * opt-out is active the relay reports none of the runtime module's
 * prompt-source detections. The last test in this file reads both texts.
 */
const EXCLUDED: Record<string, string> = {
  'telemetry/relay.ts':
    'AIM client causal-denial relay. Own switch (telemetry.enabled + relay.enabled), ' +
    'default off. Exclusion is stated in README.md and in the first-run disclosure. ' +
    'Tracked for review as a joint DPO/CA question. The runtime module feeds this ' +
    'channel one input, its prompt-source detection, and the master opt-out does ' +
    'reach that input, when it is handed over and again when the relay sends it: ' +
    'see RUNTIME_DETECTION_SEAM below.',

  // --- Caller-initiated functional clients -------------------------------------
  //
  // These are not observational channels. Each transmits only when the caller
  // invokes it, to an endpoint the caller supplies, carrying the payload the
  // caller passed in. The master opt-out governs data WE collect and send about
  // the user; switching it on must not silently break the API calls the user
  // asked the SDK to make. That is a different consent question, and answering it
  // with isOptedOut() would be the wrong control.
  //
  // They are listed rather than filtered out so the census still SEES them: if one
  // of these ever grows an observational side-channel, it stays in scope and the
  // reason below stops being true.
  'client/AIMClient.ts':
    'The AIM API client. Caller-supplied base URL, caller-initiated requests. This is ' +
    'the SDK performing the operation it was asked to perform.',
  'a2a/A2AClient.ts':
    'A2A protocol client. Caller-initiated messages to a peer agent the caller names.',
  'auth/oauth.ts':
    'OAuth token exchange against the issuer the caller configured. Required for the ' +
    'authenticated calls the caller is making.',
  'secrets/SecretsClient.ts':
    'Secrets backend client. Caller-supplied endpoint, caller-initiated reads.',
  'local/CrlCache.ts':
    'Revocation list fetch. Security-critical input to a verification decision: ' +
    'suppressing it would fail OPEN on revoked credentials, which is the opposite ' +
    'of what an opt-out should do.',
  'arp/proxy/forward.ts':
    'ARP CLI proxy forwarder. Forwards the caller traffic it was explicitly started ' +
    'to proxy, to the upstream the operator configured.',
};

/**
 * Channels whose gate lives at the construction site rather than inside the
 * module. Listing one here is not an exemption: the guard named below is
 * asserted to still exist, so deleting it fails this test.
 */
const GATED_AT_CALLSITE: Record<string, { site: string; guard: RegExp }> = {
  'arp/intelligence/adapters.ts': {
    site: 'arp/intelligence/coordinator.ts',
    // L2 constructs an adapter only when the operator switched it on AND named a
    // destination. Both halves matter: `enabled` must be exactly `true` (not merely
    // `!== false`) so an absent value from a shallow-merged partial config means off,
    // and an explicit `adapter` so no destination is ever chosen from ambient
    // environment state. Deleting either half re-opens the default-on vendor egress
    // this guard exists to prevent, and fails this test.
    //
    // Both halves now live in `resolveL2Adapter`, which is the ONLY caller of
    // `createAdapter` in this file. That is a tightening, not a move: before #457's
    // F-2 fix the gate sat in the constructor and `describeL2Status` reached
    // `createAdapter` down a second path this census never covered. The pattern
    // therefore pins the ORDER — enabled, then adapter, then construction — so that
    // dropping a half or hoisting the call above either check fails here.
    guard: /intelligence\?\.enabled\s*!==\s*true[\s\S]{0,240}?if\s*\(!intelligence\.adapter\)[\s\S]{0,240}?createAdapter\(/,
  },
  'arp/telemetry/gtin.ts': {
    site: 'arp/index.ts',
    // The forwarder is never constructed while opted out.
    guard: /this\.config\.gtin\?\.enabled\s*&&\s*!optedOut/,
  },
};

/**
 * The path of a runtime module's detection into and out of the causal-denial
 * channel.
 *
 * The client records a runtime module's prompt-source detection only through
 * `runtimeDetection` in `client/AIMClient.ts`, and the module answers only
 * through `promptDetection` in `arp/index.ts`. `telemetry/relay.ts` sends what
 * the client recorded, and for a record that holds such a detection it asks
 * the client again, at its one send, through `maySend`. Both client checks are
 * the one function `runtimeDetectionAllowed`, which asks the module's
 * `optedOut`. Each guard below is asserted to still exist, so deleting a
 * switch or the opt-out from this path fails this test.
 */
const RUNTIME_DETECTION_SEAM = {
  client: {
    site: 'client/AIMClient.ts',
    // Both switches, each exactly `true`, an attached module, and the module
    // answering exactly `false` to "opted out?". The order is pinned.
    allowed:
      /private runtimeDetectionAllowed\(\): boolean \{\s*if\s*\(\s*!this\.telemetryEnabled\s*\|\|\s*this\.relayConfig\?\.enabled\s*!==\s*true\s*\|\|\s*!this\.runtime\s*\)\s*return false;\s*try\s*\{\s*return this\.runtime\.optedOut\(\)\s*===\s*false;\s*\}\s*catch\s*\{\s*return false;\s*\}/,
    // That check comes before the module is asked for a detection.
    guard:
      /if\s*\(\s*!this\.runtimeDetectionAllowed\(\)\s*\|\|\s*!this\.runtime\s*\)\s*return undefined;\s*return runtimeDetectionInput\(this\.runtime\.promptDetection\(/,
    // The client's relay is built with the same check as its gate.
    relayGate: /new CorrelatedRelay\(\s*\{[^}]*\},\s*\(\)\s*=>\s*this\.runtimeDetectionAllowed\(\)\s*\)/,
    // Every relay the client builds: one.
    relays: /new CorrelatedRelay\s*\(/g,
    // `telemetryEnabled` is the capture switch and nothing else.
    captureSwitch: /this\.telemetryEnabled\s*=\s*telemetry\.enabled\s*===\s*true;/,
    // The module is asked at this one site.
    ask: /\.promptDetection\s*\(/g,
  },
  relay: {
    site: 'telemetry/relay.ts',
    // The check is made for each record immediately before its request.
    guard:
      /if\s*\(\s*indicator\.eventType\s*===\s*RELAY_EVENT_TYPE\s*&&\s*this\.maySend\(rec\)\s*\)\s*\{\s*const outcome = await this\.post\(indicator\);/,
    // A record with a runtime module's detection goes out only with a technique
    // id from the list and a gate that answers exactly `true`.
    maySend:
      /private maySend\(rec: CorrelatedRecord\): boolean \{\s*if\s*\(rec\.detection\?\.detector\s*!==\s*RUNTIME_PROMPT_DETECTOR\)\s*return true;\s*if\s*\(!isValidTechniqueId\(rec\.detection\.techniqueId\)\)\s*return false;\s*try\s*\{\s*return this\.runtimeDetectionGate\?\.\(\)\s*===\s*true;\s*\}\s*catch\s*\{\s*return false;\s*\}/,
    // The relay sends at this one site, and requests at one site inside it.
    posts: /this\.post\s*\(/g,
    requests: /this\.fetchImpl\s*\(/g,
  },
  runtime: {
    site: 'arp/index.ts',
    // The master opt-out is read first, on every call, before anything is answered.
    guard:
      /promptDetection\(correlationId: string\): RuntimePromptDetection \| undefined \{\s*if\s*\(isOptedOut\(this\.config\.signatureTelemetry\)\)\s*return undefined;/,
    // What the module tells the client and, through it, the relay.
    optedOut: /optedOut\(\): boolean \{\s*return isOptedOut\(this\.config\.signatureTelemetry\);\s*\}/,
    // The kept detections are handed out at this one site.
    read: /this\.promptDetections\.get\s*\(/g,
  },
};

function walk(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    if (statSync(p).isDirectory()) {
      if (entry === 'node_modules' || entry === 'dist') continue;
      walk(p, out);
    } else if (entry.endsWith('.ts') && !entry.endsWith('.test.ts')) {
      out.push(p);
    }
  }
  return out;
}

/**
 * Strip comments before looking for senders. `src/index.ts` documents Express and
 * Fastify integration with `app.post(...)` examples in JSDoc; counting those as
 * telemetry egress made the census report a module that transmits nothing.
 */
function stripComments(src: string): string {
  return src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
}

/**
 * Any call that puts bytes on the wire, including an injected or aliased sender.
 *
 * `telemetry/relay.ts` transmits via `this.fetchImpl(...)`, so a matcher looking
 * only for a literal `fetch(` does not see it — and a channel is invisible to
 * this census exactly when it is hardest to notice by hand. Match any
 * fetch-shaped identifier, bare or as a member call.
 */
/**
 * A module transmits if it calls fetch/axios, or calls `.request(` on anything.
 *
 * The trailing alternative is deliberately broad. The previous pattern required the
 * literal `https.request(` or `http.request(`, and the L2 vendor adapter calls
 * `mod.request(...)` where `const mod = useHttp ? nodeRequire('http') : https` — so
 * aliasing the module through a variable made the biggest egress in the package
 * invisible to its own census. Matching any `.request(` costs a few false positives,
 * which are cheap to triage into EXCLUDED, and closes an evasion that was not
 * deliberate but worked perfectly.
 */
const SENDER = /(^|[^A-Za-z0-9_$.])fetch[A-Za-z0-9_$]*\s*\(|\.\s*fetch[A-Za-z0-9_$]*\s*\(|\baxios\.|\.\s*request\s*\(/;

/**
 * Modules that must appear in the census, whatever the matcher is doing.
 *
 * These are positive controls. A census that stops seeing one of these has broken,
 * and "no offenders" from a broken census reads exactly like a clean result.
 * `arp/intelligence/adapters.ts` is here because it was invisible for two months.
 */
const MUST_BE_COUNTED = [
  'arp/intelligence/adapters.ts',
  'arp/telemetry/signature/emitter.ts',
  'arp/telemetry/gtin.ts',
];

/**
 * Modules that transmit anything off this process.
 *
 * The question this census asks used to be "what leaves for the OpenA2A registry".
 * That framing is why the L2 vendor channel went uncounted: it addresses
 * `api.anthropic.com`, so a registry-scoped filter could never see it, and widening
 * the host list alone would not have helped because the send was also aliased. The
 * question is now "what leaves this process", and the destination is a property to
 * disclose rather than a condition for being counted.
 */
function egressModules(): string[] {
  const hits: string[] = [];
  for (const file of walk(SRC)) {
    const code = stripComments(readFileSync(file, 'utf-8'));
    if (SENDER.test(code)) hits.push(relative(SRC, file));
  }
  return hits.sort();
}

describe('telemetry egress census', () => {
  it('finds the channels at all — the census is not silently empty', () => {
    // Without this, every assertion below passes vacuously if walk() or the
    // matcher breaks and the census returns nothing.
    const mods = egressModules();
    expect(mods.length).toBeGreaterThanOrEqual(3);
  });

  it('sees every module it is known to have missed before', () => {
    // Named positive controls. The census was believed to pin the whole channel
    // set while silently omitting the L2 vendor adapter, and nothing failed.
    const mods = egressModules();
    const missing = MUST_BE_COUNTED.filter(m => !mods.includes(m));
    expect(
      missing,
      'The census no longer sees these modules, so it is not measuring what it claims:\n' +
        missing.map(m => `  - ${m}`).join('\n') +
        '\n\nFix the matcher rather than removing the entry.',
    ).toEqual([]);
  });

  it('every registry egress module consults the master opt-out, or is a disclosed exclusion', () => {
    const offenders: string[] = [];

    for (const mod of egressModules()) {
      if (mod in EXCLUDED) continue;
      if (mod in GATED_AT_CALLSITE) continue; // its guard is asserted separately below
      const src = readFileSync(join(SRC, mod), 'utf-8');
      if (!src.includes('isOptedOut')) offenders.push(mod);
    }

    expect(
      offenders,
      `These modules send to ${REGISTRY_HOST} without consulting isOptedOut():\n` +
        offenders.map(o => `  - ${o}`).join('\n') +
        '\n\nWire each to isOptedOut(), or add it to EXCLUDED with the reason and ' +
        'the user-facing text that discloses it.',
    ).toEqual([]);
  });

  it('call-site gates still exist — a channel listed as gated elsewhere really is', () => {
    for (const [mod, { site, guard }] of Object.entries(GATED_AT_CALLSITE)) {
      const siteSrc = readFileSync(join(SRC, site), 'utf-8');
      expect(
        guard.test(siteSrc),
        `${mod} is recorded as gated at ${site}, but that guard is gone. ` +
          `Either restore it, or wire ${mod} to isOptedOut() directly.`,
      ).toBe(true);
    }
  });

  it('the known ARP channels are present and gated — guards against a matcher that stops matching', () => {
    const mods = egressModules();
    // Positive control: if these three ever drop out of the census, the matcher
    // has broken and the assertion above is no longer measuring anything.
    for (const expected of [
      'arp/intelligence/runtime-twin.ts',
      'arp/telemetry/gtin.ts',
      'arp/telemetry/signature/emitter.ts',
    ]) {
      expect(mods, `${expected} fell out of the census`).toContain(expected);
    }
  });

  it('the gated call site is the ONLY one — a second, ungated construction fails here', () => {
    // The guard pattern proves that ONE `createAdapter` call is preceded by both
    // halves of the gate. It cannot prove there is no OTHER call that is not.
    //
    // That gap was real, not hypothetical: before #457's F-2 fix this file called
    // `createAdapter` twice — once behind the constructor's gate, and once inside
    // `describeL2Status`, which the old pattern never covered. Counting the call
    // sites is what makes the guard above mean what it says.
    const src = readFileSync(join(SRC, 'arp/intelligence/coordinator.ts'), 'utf-8');
    // Every spelling that constructs an adapter, not just the factory: a direct
    // `new AnthropicAdapter(...)` here would reach the vendor without passing the
    // gate, and the factory-only count let exactly that mutant through when the
    // delta review planted it.
    const calls = src.match(/(?<![\w.])createAdapter\s*\(|new\s+\w*Adapter\s*\(/g) ?? [];
    expect(
      calls.length,
      `coordinator.ts constructs an adapter at ${calls.length} sites (${calls.join(', ')}). ` +
        'The census can ' +
        'only vouch for the gated one. Route every construction through ' +
        '`resolveL2Adapter`, or this channel is ungated on the extra path.',
    ).toBe(1);
  });

  it('a runtime module detection reaches the relay only behind both switches and the master opt-out', () => {
    const { client, relay, runtime } = RUNTIME_DETECTION_SEAM;

    const clientSrc = stripComments(readFileSync(join(SRC, client.site), 'utf-8'));
    expect(
      client.allowed.test(clientSrc),
      `${client.site}: runtimeDetectionAllowed() no longer needs telemetry.enabled, telemetry.relay.enabled, ` +
        'an attached module and the module answering that it is not opted out. Restore all four.',
    ).toBe(true);
    expect(
      client.guard.test(clientSrc),
      `${client.site} no longer asks the runtime module for a detection only after ` +
        'runtimeDetectionAllowed(). Restore the guard in runtimeDetection().',
    ).toBe(true);
    expect(
      client.captureSwitch.test(clientSrc),
      `${client.site}: telemetryEnabled is no longer exactly telemetry.enabled === true, so the guard ` +
        'above no longer means the capture switch is on.',
    ).toBe(true);
    const asks = clientSrc.match(client.ask) ?? [];
    expect(
      asks.length,
      `${client.site} asks the runtime module at ${asks.length} sites. The guard vouches for one: ` +
        'route every read through runtimeDetection().',
    ).toBe(1);
    expect(
      client.relayGate.test(clientSrc),
      `${client.site} no longer builds its relay with runtimeDetectionAllowed() as the gate, so the relay ` +
        'would send a runtime module detection without asking at the time of sending.',
    ).toBe(true);
    const relays = clientSrc.match(client.relays) ?? [];
    expect(
      relays.length,
      `${client.site} builds a relay at ${relays.length} sites. The gate above vouches for one.`,
    ).toBe(1);

    const relaySrc = stripComments(readFileSync(join(SRC, relay.site), 'utf-8'));
    expect(
      relay.guard.test(relaySrc),
      `${relay.site}: flushOnce() no longer calls maySend() for each record immediately before its request.`,
    ).toBe(true);
    expect(
      relay.maySend.test(relaySrc),
      `${relay.site}: maySend() no longer holds back a runtime module detection that has no technique id ` +
        'from the list, or one the gate does not allow at the time of sending.',
    ).toBe(true);
    for (const [name, pattern] of [['post', relay.posts], ['fetchImpl', relay.requests]] as const) {
      const sites = relaySrc.match(pattern) ?? [];
      expect(
        sites.length,
        `${relay.site} calls ${name} at ${sites.length} sites. maySend() vouches for one send.`,
      ).toBe(1);
    }

    const runtimeSrc = stripComments(readFileSync(join(SRC, runtime.site), 'utf-8'));
    expect(
      runtime.guard.test(runtimeSrc),
      `${runtime.site}: promptDetection() no longer reads the master opt-out before it answers.`,
    ).toBe(true);
    expect(
      runtime.optedOut.test(runtimeSrc),
      `${runtime.site}: optedOut() no longer answers with the master opt-out.`,
    ).toBe(true);
    const reads = runtimeSrc.match(runtime.read) ?? [];
    expect(
      reads.length,
      `${runtime.site} reads the kept prompt detections at ${reads.length} sites. The guard vouches ` +
        'for one: promptDetection().',
    ).toBe(1);
  });

  it('the disclosure and the README say what the master opt-out does to the causal-denial relay', () => {
    const disclosure = readFileSync(join(SRC, 'arp/telemetry/signature/disclosure.ts'), 'utf-8');
    const readme = readFileSync(join(SRC, '..', 'README.md'), 'utf-8').replace(/\s+/g, ' ');

    // Neither text says the opt-out leaves the relay untouched.
    expect(disclosure).not.toContain('does not govern it');
    expect(readme).not.toContain('controlled solely by its own');

    expect(disclosure).toContain('This opt-out does not switch that relay off.');
    expect(disclosure).toContain("the relay reports none of this module\\'s prompt-source");
    expect(readme).toContain(
      "This opt-out does not switch that channel off. While it is active, the relay reports none of the " +
        "runtime module's prompt-source detections, including one recorded before you opted out.",
    );
    // The statement of the event names the case that is not reported.
    expect(readme).toContain('A flagged prompt source with no technique id on the list is not reported');
  });

  it('no text says a flagged record is dropped for good by the opt-out alone', () => {
    // The relay asks whether a runtime module's detection may be sent only
    // when its timer reads the local log (maySend, inside flushOnce). A record
    // the timer did not reach while the operator was opted out, or had no
    // module attached, is still waiting. Every text that says what happens to
    // such a record says so; AIMClient.runtime-detection.test.ts holds the
    // behaviour itself.
    const flat = (...parts: string[]) => readFileSync(join(SRC, ...parts), 'utf-8').replace(/\s+/g, ' ');
    const comments = (text: string) => text.replace(/ \* /g, ' ').replace(/ \/\/ /g, ' ');
    const texts: Record<string, string> = {
      'README.md': flat('..', 'README.md'),
      'CHANGELOG.md': flat('..', 'CHANGELOG.md'),
      'src/client/AIMClient.ts': comments(flat('client/AIMClient.ts')),
      'src/telemetry/relay.ts': comments(flat('telemetry/relay.ts')),
      'src/telemetry/correlated-record.ts': comments(flat('telemetry/correlated-record.ts')),
      'src/types/index.ts': comments(flat('types/index.ts')),
      'src/arp/index.ts': comments(flat('arp/index.ts')),
      'src/arp/telemetry/signature/disclosure.ts': flat('arp/telemetry/signature/disclosure.ts'),
    };
    const unconditional = [
      'it is not sent later',
      'is not sent after you opt out',
      'is not sent after the operator opts out',
      'After the module is detached or opted out, a record already in the local log is not sent',
      'the record is not sent later',
      'is passed over and is not sent later. So',
      'is not sent once the opt-out is active',
    ];
    for (const [file, text] of Object.entries(texts)) {
      for (const phrase of unconditional) {
        expect(text.includes(phrase), `${file} says "${phrase}" without the condition that the timer reached the record.`).toBe(
          false,
        );
      }
    }

    for (const file of ['README.md', 'CHANGELOG.md']) {
      expect(texts[file], file).toContain(
        'A flagged record the timer reaches while you are opted out or have no module attached is passed over',
      );
      expect(texts[file], file).toContain('A flagged record the timer did not reach in that time is still waiting');
      expect(texts[file], file).toContain('correlated-relay-cursor.json');
    }
    expect(texts['README.md']).toContain('it does not read the log when the process starts or when it ends');
    expect(texts['README.md']).toContain(
      'a client with both switches on starts at the first verification that is answered with allow or deny',
    );
    expect(texts['README.md']).toContain(
      'One the relay did not reach while the opt-out was active can be sent after you lift it',
    );
    expect(texts['src/client/AIMClient.ts']).toContain('is still waiting');
    expect(texts['src/telemetry/relay.ts']).toContain('is still waiting');

    // The code the texts describe: the question is asked in one place, inside
    // the timed reading, and the client starts the relay from a verification.
    const relaySrc = readFileSync(join(SRC, 'telemetry/relay.ts'), 'utf-8');
    expect(relaySrc.match(/this\.maySend\(/g) ?? []).toHaveLength(1);
    expect(relaySrc.match(/this\.flushOnce\(\)/g) ?? []).toHaveLength(1);
    expect(relaySrc).toMatch(/setInterval\(\(\) => \{\s*void this\.flushOnce\(\);\s*\}, this\.intervalMs\)/);
    const clientSrc = readFileSync(join(SRC, 'client/AIMClient.ts'), 'utf-8');
    expect(clientSrc.match(/this\.ensureRelay\(\)/g) ?? []).toHaveLength(1);
    expect(clientSrc.match(/this\.getJoiner\(\)/g) ?? []).toHaveLength(1);
    expect(clientSrc.match(/\.flushOnce\(/g) ?? []).toHaveLength(0);
  });

  it('every EXCLUDED entry still exists and still sends — stale exemptions do not linger', () => {
    const mods = egressModules();
    for (const mod of Object.keys(EXCLUDED)) {
      expect(
        mods,
        `${mod} is exempted but no longer sends to the registry. Remove the exemption.`,
      ).toContain(mod);
    }
  });
});
