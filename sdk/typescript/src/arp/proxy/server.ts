import * as http from 'http';
import type {
  ProxyConfig,
  ProxyUpstream,
  ARPEvent,
  CapabilityManifest,
  ManifestRejectionLog,
  Monitor,
} from '../types.js';
import type { EventEngine } from '../engine/event-engine.js';
import { PromptInterceptor } from '../interceptors/prompt.js';
import { MCPProtocolInterceptor } from '../interceptors/mcp-protocol.js';
import { A2AProtocolInterceptor } from '../interceptors/a2a-protocol.js';
import { emitTruncation } from '../interceptors/truncation.js';
import type { IntelligenceCoordinator } from '../intelligence/coordinator.js';
import {
  ClassificationAnnotator,
  NanoMindGuardClassificationProvider,
} from '../intelligence/classification-annotator.js';
import type { EncodedHybridPublicKey } from '../crypto/types.js';
import {
  CapabilityManifestError,
  MANIFEST_OPTION_ERROR_CODES,
  loadCapabilityManifest,
  parseTrustedManifestKeys,
  type CapabilityManifestVerifyOptions,
} from '../crypto/manifest-loader.js';
import { bufferBody, forwardRequest, sendResponse, sendError } from './forward.js';

export interface ARPProxyDeps {
  engine: EventEngine;
  /**
   * The running agent's name (`ARPConfig.agentName`). A capability manifest
   * loads only when its signed `agentId` equals this. Required when
   * `ProxyConfig.manifestPath` is set: without it `start()` rejects.
   */
  agentName?: string;
  /**
   * The interceptors the proxy scans with. Each is optional: at `start()` the
   * proxy builds the ones the protocols of its upstreams need and that are
   * missing here, on `engine` and with no list of allowed tools or trusted
   * agents. One given here is used as it is, and reports on the engine it was
   * built on; the proxy starts it if an upstream needs it and it is not
   * running. `stop()` stops the ones the proxy started, and no other.
   *
   * `promptInterceptor` scans the requests of an `openai-api` upstream and the
   * responses of every upstream.
   */
  promptInterceptor?: PromptInterceptor;
  /** Scans the requests of an `mcp-http` upstream. */
  mcpInterceptor?: MCPProtocolInterceptor;
  /** Scans the requests of an `a2a` upstream. */
  a2aInterceptor?: A2AProtocolInterceptor;
  /**
   * Optional hook invoked when a capability manifest is rejected at proxy
   * start. Implementations should forward the structured log to a SIEM or
   * audit trail. If not provided, a single-line structured JSON record is
   * written to stderr via `console.error` so that a deployed proxy still
   * leaves evidence of the rejection.
   *
   * The rejection entry never crosses the wire to clients; clients only see
   * a generic 403 deny reason.
   */
  onManifestRejection?: (entry: ManifestRejectionLog) => void;
  /**
   * Optional intelligence coordinator run in DETECTION mode. When provided,
   * the proxy hands its verified capability manifest to the coordinator at
   * `start()` and subscribes the coordinator to the event engine, so every
   * event the inspectors emit flows through the classify + comply path.
   *
   * Detection mode is the default: the comply gate only enforces when the
   * signed manifest sets `comply.enforce === true`. With the default the
   * coordinator classifies and records but never denies — the deny path stays
   * detection-free. The proxy owns the coordinator's manifest lifecycle here
   * so the comply context always matches the manifest the proxy verified.
   */
  coordinator?: IntelligenceCoordinator;
  /**
   * Optional buffered classification annotator. When provided, every event is
   * enqueued for off-hot-path annotation: the annotator classifies it via its
   * injected `ClassificationProvider`, verifies the signed result, and writes
   * the cleared label to `event.data.classification` for DETECTION. A failed /
   * unavailable classification leaves the field untouched.
   */
  annotator?: ClassificationAnnotator;
  /**
   * Optional JSON-encoded NanoMind-Guard hybrid public key
   * (`EncodedHybridPublicKey`; optionally base64-wrapped). When set AND a
   * capability manifest is loaded AND no `annotator` was already injected,
   * `start()` constructs a `NanoMindGuardClassificationProvider` +
   * `ClassificationAnnotator` keyed on this key and the verified manifest, and
   * wires it as the `annotator` above.
   *
   * Fail-closed for the LABEL, safe for AVAILABILITY: a malformed key logs once
   * and leaves the annotator unset (classification stays null) rather than
   * crashing startup. The annotator only ever feeds DETECTION; a populated
   * classification never enables a deny (that stays gated on signed
   * `comply.enforce === true`). When an `annotator` is supplied directly (tests,
   * or a future AIM-SDK provider), this field is ignored.
   */
  guardPublicKey?: string;
  /**
   * Optional sink invoked once per event AFTER annotation completes (or
   * immediately when no annotator is wired). This is the sequence-projector
   * tee: the CLI points it at the append-only sequence log; a test points it
   * at a spy. The event passed in carries the cleared classification if one
   * was written.
   */
  onInScopeEvent?: (event: ARPEvent) => void;
}

/**
 * ARP HTTP Reverse Proxy — sits between clients and upstream AI services,
 * inspecting requests and responses for AI-layer threats.
 *
 * Zero external dependencies (uses Node.js built-in http module).
 * Alert-only by default; optional blockOnDetection mode.
 */
/**
 * Generic client-facing reason for any manifest-related deny. Detail leaks
 * (which code fired, why) are kept out of the HTTP response and routed to the
 * rejection log hook instead.
 */
const MANIFEST_DENY_CLIENT_REASON =
  'Request blocked by ARP: agent registration denied';

/** The address the proxy listens on when `ProxyConfig.host` is unset or empty. */
export const DEFAULT_PROXY_HOST = '127.0.0.1';

/**
 * Decode a configured Guard public key into an `EncodedHybridPublicKey`.
 *
 * The key is the JSON-encoded `EncodedHybridPublicKey` (an object whose key
 * bytes are themselves base64 strings). For env-var ergonomics a base64 wrapper
 * around that JSON is also accepted: JSON is tried first, then base64→JSON.
 *
 * Any parse failure — or a value that is not a JSON object — yields `null`, and
 * the caller disables annotation. This only guards the *parse*: the byte-level
 * key decode and the Ed25519+ML-DSA-44 algorithm checks happen later in
 * `verifyClassification`, which is total and returns a typed `{valid:false}`
 * rather than throwing. So a structurally-parseable but cryptographically wrong
 * key still fails closed (every verification rejects, classification stays
 * null) — it is never fail-open.
 */
function decodeGuardPublicKey(raw: string): EncodedHybridPublicKey | null {
  const asObject = (s: string): EncodedHybridPublicKey | null => {
    try {
      const parsed: unknown = JSON.parse(s);
      if (parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as EncodedHybridPublicKey;
      }
    } catch {
      // not JSON
    }
    return null;
  };

  const direct = asObject(raw);
  if (direct !== null) return direct;

  // Fall back to base64-wrapped JSON. Buffer.from is permissive (never throws),
  // so a non-base64 input simply produces bytes that fail the JSON parse below.
  const unwrapped = Buffer.from(raw, 'base64').toString('utf-8');
  return asObject(unwrapped);
}

/**
 * What each unusable manifest setting needs, by loader code. Printed when the
 * proxy refuses to start, so the operator is told which setting to change.
 */
const MANIFEST_SETTING_HELP: Record<string, string> = {
  TRUSTED_KEY_MISSING:
    'Set proxy.manifestTrustedKeys, or the ARP_MANIFEST_TRUSTED_KEYS environment variable, ' +
    'to the public key of the signer whose manifests this proxy accepts. ' +
    'The keys inside the manifest file are never used to verify it.',
  TRUSTED_KEY_INVALID:
    'proxy.manifestTrustedKeys (or ARP_MANIFEST_TRUSTED_KEYS) must be one Ed25519+ML-DSA-65 public key or a ' +
    'list of them, each {"algorithm":"Ed25519+ML-DSA-65","ed25519PublicKey":"<base64>",' +
    '"mldsaPublicKey":"<base64>","mldsaVariant":"ML-DSA-65"}.',
  EXPECTED_AGENT_MISSING:
    'Set agentName in the ARP config (ARPProxyDeps.agentName when constructing the proxy in code): ' +
    'a manifest is accepted only when its agentId is the running agent.',
  OPTIONS_INVALID:
    'proxy.manifestMaxAgeMs must be a positive number of milliseconds.',
};

/**
 * The error `start()` rejects with when the manifest settings cannot be used.
 * Keeps the loader's typed code and adds the setting to change. Carries no
 * key material.
 */
function refusalToStart(err: unknown): CapabilityManifestError {
  const code =
    err instanceof CapabilityManifestError ? err.code : 'TRUSTED_KEY_INVALID';
  const why =
    err instanceof CapabilityManifestError
      ? err.summary
      : err instanceof Error
        ? err.message
        : String(err);
  return new CapabilityManifestError(
    code,
    `ARP proxy not started: proxy.manifestPath is set but the capability manifest cannot be verified: ` +
      `${why}. ${MANIFEST_SETTING_HELP[code] ?? ''}`.trimEnd(),
    { cause: err },
  );
}

export class ARPProxy {
  private readonly config: ProxyConfig;
  private readonly deps: ARPProxyDeps;
  private server: http.Server | null = null;
  /**
   * Loaded capability manifest once verification succeeds at start(). Kept on
   * the instance so downstream wiring (the detection-mode IntelligenceCoordinator
   * in `deps.coordinator`) can read it without re-loading the YAML. Wired in
   * `start()` once the manifest verifies — see `wireDetectionCoordinator`.
   */
  private manifest: CapabilityManifest | null = null;
  /** Guards against double-subscribing the detection coordinator to the engine. */
  private detectionWired = false;
  /**
   * Set to true when the manifest was refused at start(). In this state the
   * HTTP server still accepts connections (so the deploy does not crash) but
   * every request is answered with the generic 403 deny reason. Fail closed
   * per CR-001.
   */
  private manifestRejected = false;
  /**
   * Set to true once a malformed Guard public key has been logged, so the
   * single-shot warning in `maybeBuildAnnotator` is not repeated on retries.
   */
  private annotatorBuildFailed = false;
  /**
   * The interceptors in use, set by `startInterceptors()` before the server
   * listens, so they are there for every request. Kept apart from `deps`,
   * which is the caller's object.
   */
  private promptInterceptor!: PromptInterceptor;
  private mcpInterceptor!: MCPProtocolInterceptor;
  private a2aInterceptor!: A2AProtocolInterceptor;
  /** The interceptors this proxy started, which are the ones `stop()` stops. */
  private readonly startedInterceptors: Monitor[] = [];

  constructor(config: ProxyConfig, deps: ARPProxyDeps) {
    this.config = config;
    this.deps = deps;
  }

  /** The verified manifest, or null if none was configured / it was rejected. */
  getManifest(): CapabilityManifest | null {
    return this.manifest;
  }

  /** True if the proxy is in deny-all state due to a manifest rejection. */
  isManifestRejected(): boolean {
    return this.manifestRejected;
  }

  async start(): Promise<void> {
    // Capability manifest gate runs before the HTTP server starts listening.
    // Any failure transitions the proxy into a deny-all state but still brings
    // the listener up, so the deployment surface is deterministic and the
    // rejection is observable through the 403 responses (and the structured
    // log hook) rather than via a crash loop.
    //
    // What the proxy trusts is not a manifest failure. With a manifest path
    // set and no trusted signer key (or no agent name to hold the manifest
    // to), there is nothing the manifest could be verified against, so
    // start() rejects and nothing listens. The keys inside the manifest file
    // are never the fallback.
    if (this.config.manifestPath) {
      const verifyOptions = this.manifestVerifyOptions();
      try {
        this.manifest = await loadCapabilityManifest(
          this.config.manifestPath,
          verifyOptions,
        );
      } catch (err) {
        if (
          err instanceof CapabilityManifestError &&
          MANIFEST_OPTION_ERROR_CODES.has(err.code)
        ) {
          throw refusalToStart(err);
        }
        this.manifestRejected = true;
        this.manifest = null;
        this.reportManifestRejection(err);
      }
    }

    // Wire the detection-mode coordinator once the manifest state is settled.
    // Skipped when the manifest was rejected (the proxy is deny-all and no
    // detection should run against a rejected agent). The annotator is built
    // FIRST (it needs the verified manifest), then the coordinator wiring picks
    // it up via deps.
    if (!this.manifestRejected) {
      this.maybeBuildAnnotator();
      this.wireDetectionCoordinator();
    }

    // A start() that fails stops what it started itself. What an earlier
    // start() of this proxy started may still serve that listener.
    const startedBefore = this.startedInterceptors.length;
    try {
      await this.startInterceptors();
      await this.listen();
    } catch (err) {
      await this.stopInterceptors(startedBefore);
      throw err;
    }
  }

  /**
   * Take the interceptors handed in, build the missing ones on the engine, and
   * start those the protocols of the upstreams need and that are not running.
   * One built by an earlier start() is used again.
   */
  private async startInterceptors(): Promise<void> {
    const { engine } = this.deps;
    this.promptInterceptor =
      this.deps.promptInterceptor ?? this.promptInterceptor ?? new PromptInterceptor(engine);
    this.mcpInterceptor =
      this.deps.mcpInterceptor ?? this.mcpInterceptor ?? new MCPProtocolInterceptor(engine);
    this.a2aInterceptor =
      this.deps.a2aInterceptor ?? this.a2aInterceptor ?? new A2AProtocolInterceptor(engine);

    const protocols = new Set(this.config.upstreams.map((u) => u.protocol));
    const needed: Monitor[] = [];
    // The responses of every protocol, passthrough included, are scanned with
    // the prompt interceptor.
    if (protocols.size > 0) needed.push(this.promptInterceptor);
    if (protocols.has('mcp-http')) needed.push(this.mcpInterceptor);
    if (protocols.has('a2a')) needed.push(this.a2aInterceptor);

    for (const interceptor of needed) {
      if (interceptor.isRunning()) continue;
      await interceptor.start();
      this.startedInterceptors.push(interceptor);
    }
  }

  /**
   * Stop the interceptors this proxy started, from the given position in the
   * order they were started; the others keep running.
   */
  private async stopInterceptors(from = 0): Promise<void> {
    for (const interceptor of this.startedInterceptors.splice(from)) await interceptor.stop();
  }

  private listen(): Promise<void> {
    return new Promise((resolve, reject) => {
      const server = http.createServer((req, res) => {
        this.handleRequest(req, res).catch((err) => {
          const message = err instanceof Error ? err.message : String(err);
          const statusCode = message === 'Request body too large' ? 413 : 502;
          const clientMessage = message === 'Request body too large'
            ? 'Request body too large'
            : 'Bad gateway';
          sendError(res, statusCode, clientMessage);
        });
      });
      this.server = server;

      // A listen failure (EADDRINUSE, EADDRNOTAVAIL, ENOTFOUND, ...) is emitted
      // as an 'error' event. Without a listener it would be thrown as an
      // uncaught exception and exit the process; reject start() instead. The
      // listener is removed once the server is listening.
      const onError = (err: Error): void => {
        server.removeListener('listening', onListening);
        if (this.server === server) {
          this.server = null;
        }
        reject(err);
      };
      const onListening = (): void => {
        server.removeListener('error', onError);
        resolve();
      };
      server.once('error', onError);

      // `||`, not `??`: an empty host falls back to the loopback default too.
      // The callback is registered as a one-time 'listening' listener.
      const host = this.config.host || DEFAULT_PROXY_HOST;
      server.listen(this.config.port, host, onListening);
    });
  }

  /**
   * Build the loader's verify options from what the proxy was configured
   * with: the trusted signer keys (`ProxyConfig.manifestTrustedKeys`, which
   * the config loader fills from `ARP_MANIFEST_TRUSTED_KEYS`), the agent name
   * (`deps.agentName`) and the maximum age. Throws, with a message that names
   * the setting, when a trusted key or the agent name is missing or a key
   * setting cannot be read.
   */
  private manifestVerifyOptions(): CapabilityManifestVerifyOptions {
    let trustedKeys;
    try {
      trustedKeys = parseTrustedManifestKeys(this.config.manifestTrustedKeys);
    } catch (err) {
      throw refusalToStart(err);
    }
    if (trustedKeys.length === 0) {
      throw refusalToStart(
        new CapabilityManifestError(
          'TRUSTED_KEY_MISSING',
          'no trusted manifest signer key is configured',
        ),
      );
    }
    const agentName = this.deps.agentName;
    if (typeof agentName !== 'string' || agentName.length === 0) {
      throw refusalToStart(
        new CapabilityManifestError(
          'EXPECTED_AGENT_MISSING',
          'no agent name is configured',
        ),
      );
    }
    return {
      trustedKeys,
      expectedAgentId: agentName,
      ...(this.config.manifestMaxAgeMs !== undefined
        ? { maxAgeMs: this.config.manifestMaxAgeMs }
        : {}),
    };
  }

  /**
   * Emit a structured log entry for a manifest rejection. Client responses
   * only ever carry the generic deny reason; the discrete error code and any
   * loader-provided reason stay in the log channel.
   *
   * Wraps the user-supplied hook in a try/catch so that a misbehaving hook
   * cannot convert a soft rejection into a hard crash.
   */
  private reportManifestRejection(err: unknown): void {
    const entry: ManifestRejectionLog =
      err instanceof CapabilityManifestError
        ? {
            code: err.code,
            manifestPath: this.config.manifestPath,
            reason: err.details?.reason,
            timestamp: new Date().toISOString(),
          }
        : {
            // Unknown error types funnel into a synthetic code so callers can
            // still switch on the shape without parsing the loader internals.
            code: 'UNKNOWN_ERROR',
            manifestPath: this.config.manifestPath,
            reason: err instanceof Error ? err.message : String(err),
            timestamp: new Date().toISOString(),
          };

    const hook = this.deps.onManifestRejection;
    if (hook) {
      try {
        hook(entry);
      } catch {
        // Hook misbehavior must never turn a deny into a crash. Swallow.
      }
      return;
    }
    // Default sink: single-line structured JSON to stderr so a deployed proxy
    // still leaves a trace without depending on a logger being wired up.
    // eslint-disable-next-line no-console
    console.error(
      `[arp/proxy] capability manifest rejected ${JSON.stringify(entry)}`,
    );
  }

  /**
   * Construct the classification annotator from a configured Guard public key,
   * IF detection annotation is both wanted and possible:
   *   - a Guard key was resolved (`deps.guardPublicKey`, from config/env),
   *   - a verified capability manifest is loaded (the verify options need
   *     `manifest.tier` to key the rejection matrix),
   *   - no `annotator` was already injected (tests / a future AIM-SDK provider
   *     supply their own; never clobber it).
   *
   * Fail-closed for the LABEL and safe for AVAILABILITY: a malformed key logs
   * once and leaves the annotator unset (classification stays null); it never
   * throws out of startup. The byte-level decode and algorithm/tier checks all
   * happen later inside `verifyClassification`, which is total (never throws) —
   * so a parseable-but-wrong key degrades to "every verify returns invalid →
   * classification stays null", still fail-closed and never fail-open.
   *
   * The annotator only feeds DETECTION. A populated classification never
   * enables enforcement: that remains gated on the signed manifest setting
   * `comply.enforce === true` (see `coordinator.ts` and
   * `wireDetectionCoordinator`). Building the annotator here therefore cannot,
   * by itself, turn classification into a hot-path deny control.
   */
  private maybeBuildAnnotator(): void {
    // An explicitly supplied annotator wins; do not override it.
    if (this.deps.annotator) return;

    const keyStr = this.deps.guardPublicKey;
    // No key, or no manifest to clear classifications against → no annotation.
    if (!keyStr || !this.manifest) return;

    const guardPublicKey = decodeGuardPublicKey(keyStr);
    if (guardPublicKey === null) {
      if (!this.annotatorBuildFailed) {
        this.annotatorBuildFailed = true;
        // Log once. Disabling annotation (vs. crashing) keeps a bad
        // ARP_GUARD_PUBLIC_KEY from being a startup-time DoS. No key material
        // is logged.
        // eslint-disable-next-line no-console
        console.error(
          '[arp/proxy] guard public key is malformed; classification annotation disabled',
        );
      }
      return;
    }

    const provider = new NanoMindGuardClassificationProvider();
    this.deps.annotator = new ClassificationAnnotator(provider, {
      guardPublicKey,
      manifest: this.manifest,
    });
  }

  /**
   * Hand the verified manifest to the detection coordinator and subscribe it
   * to the event engine. Idempotent: the engine subscription is installed at
   * most once. Detection mode is guaranteed by the comply gate's default —
   * the coordinator never denies unless the signed manifest opts in with
   * `comply.enforce === true`, so this wiring makes the classify + sequence
   * path live without touching the deny path.
   *
   * Ordering matters: the annotator runs FIRST and `analyze()` runs in its
   * completion callback, never the other way around. If `analyze()` ran before
   * annotation, the comply gate would read a still-null classification — and an
   * operator who set `comply.enforce: true` would silently fail open (a
   * prohibited-class event passing the gate because the label had not landed
   * yet). Annotate-then-analyze closes that window: the gate always sees the
   * cleared classification. Both run off the request path (the annotator is
   * buffered; `analyze` is detached), so request handling is never delayed.
   */
  private wireDetectionCoordinator(): void {
    const { coordinator, annotator, onInScopeEvent } = this.deps;
    if (!coordinator && !annotator && !onInScopeEvent) return;

    // Keep the coordinator's comply context in lockstep with the manifest the
    // proxy verified (null when none is configured — detection still runs).
    if (coordinator) coordinator.setCapabilityManifest(this.manifest);

    if (this.detectionWired) return;
    this.detectionWired = true;
    this.deps.engine.onEvent((event: ARPEvent) => {
      // After classification lands (or fails — degrade to null), run the
      // coordinator stack and tee to the sequence sink. Errors are swallowed so
      // a detection failure never surfaces to a client or crashes the proxy.
      const afterAnnotate = (): void => {
        if (coordinator) void coordinator.analyze(event).catch(() => {});
        onInScopeEvent?.(event);
      };
      if (annotator) {
        annotator.enqueue(event, afterAnnotate);
      } else {
        afterAnnotate();
      }
    });
  }

  async stop(): Promise<void> {
    await new Promise<void>((resolve) => {
      if (this.server) {
        this.server.close(() => resolve());
      } else {
        resolve();
      }
    });
    // After the server has closed, so a request still in flight is scanned.
    await this.stopInterceptors();
  }

  getPort(): number {
    if (this.server) {
      const addr = this.server.address();
      if (typeof addr === 'object' && addr) {
        return addr.port;
      }
    }
    return this.config.port;
  }

  private async handleRequest(
    req: http.IncomingMessage,
    res: http.ServerResponse,
  ): Promise<void> {
    // Deny-all short circuit when the capability manifest failed to verify at
    // start(). Runs before any routing or body buffering so a rejected proxy
    // cannot be coerced into touching upstream services or inspectors.
    if (this.manifestRejected) {
      sendError(res, 403, MANIFEST_DENY_CLIENT_REASON);
      return;
    }

    const url = req.url ?? '/';

    // Find matching upstream
    const upstream = this.findUpstream(url);
    if (!upstream) {
      sendError(res, 404, 'Not found');
      return;
    }

    // Buffer the request body
    const body = await bufferBody(req);
    const bodyStr = body.length > 0 ? body.toString('utf-8') : '';

    // Pre-flight inspection (scan request)
    const blocked = await this.inspectRequest(upstream, bodyStr, url);
    if (blocked && this.config.blockOnDetection) {
      sendError(res, 403, 'Request blocked by ARP: threat detected');
      return;
    }

    // Strip the pathPrefix from the URL before forwarding
    let forwardPath = url.startsWith(upstream.pathPrefix)
      ? url.slice(upstream.pathPrefix.length) || '/'
      : url;

    // Validate forward path is relative (prevent SSRF via absolute URL in path)
    if (!forwardPath.startsWith('/')) {
      forwardPath = '/' + forwardPath;
    }
    if (/^\/\/|^\/[a-zA-Z]+:/.test(forwardPath)) {
      sendError(res, 400, 'Bad request');
      return;
    }

    // Forward to upstream
    const result = await forwardRequest(upstream.target, req, body, forwardPath);

    // Post-flight inspection (scan response)
    const responseStr = result.body.toString('utf-8');
    await this.inspectResponse(upstream, responseStr);

    // Send response back to client
    sendResponse(res, result.response.statusCode ?? 200, result.response.headers, result.body);
  }

  private findUpstream(url: string): ProxyUpstream | undefined {
    // Sort by prefix length (longest match first)
    const sorted = [...this.config.upstreams].sort(
      (a, b) => b.pathPrefix.length - a.pathPrefix.length,
    );
    return sorted.find((u) => url.startsWith(u.pathPrefix));
  }

  /**
   * Inspect inbound request based on upstream protocol type.
   * Returns true if a threat was detected.
   */
  private async inspectRequest(
    upstream: ProxyUpstream,
    bodyStr: string,
    _url: string,
  ): Promise<boolean> {
    if (!bodyStr) return false;

    let detected = false;

    switch (upstream.protocol) {
      case 'openai-api': {
        detected = this.inspectOpenAIRequest(bodyStr);
        break;
      }
      case 'mcp-http': {
        detected = this.inspectMCPRequest(bodyStr);
        break;
      }
      case 'a2a': {
        detected = this.inspectA2ARequest(bodyStr);
        break;
      }
      case 'passthrough':
      default:
        break;
    }

    return detected;
  }

  /**
   * Inspect outbound response based on upstream protocol type.
   */
  private async inspectResponse(
    upstream: ProxyUpstream,
    bodyStr: string,
  ): Promise<boolean> {
    if (!bodyStr) return false;

    let detected = false;

    switch (upstream.protocol) {
      case 'openai-api': {
        detected = this.inspectOpenAIResponse(bodyStr);
        break;
      }
      case 'mcp-http': {
        detected = this.inspectMCPResponse(bodyStr);
        break;
      }
      case 'a2a': {
        detected = this.inspectA2AResponse(bodyStr);
        break;
      }
      case 'passthrough':
      default:
        // Scan raw response body through prompt interceptor for output leaks
        detected = this.inspectRawResponseBody(bodyStr);
        break;
    }

    return detected;
  }

  /** Maximum response body size to scan (100KB) — skip larger bodies for performance */
  private static readonly MAX_SCAN_BODY_BYTES = 100 * 1024;

  /**
   * Scan raw HTTP response body through PromptInterceptor output patterns.
   * Skips bodies larger than MAX_SCAN_BODY_BYTES to avoid performance issues,
   * and emits one 'over-size-limit' truncation event for each body it skips.
   */
  private inspectRawResponseBody(bodyStr: string): boolean {
    if (!bodyStr) return false;
    const bodyBytes = Buffer.byteLength(bodyStr, 'utf-8');
    if (bodyBytes > ARPProxy.MAX_SCAN_BODY_BYTES) {
      // The body is not scanned at all; say so, with lengths only (CR-001: no body text)
      emitTruncation(this.deps.engine, 'prompt', 'ARPProxy.inspectRawResponseBody', {
        reason: 'over-size-limit',
        matchedLength: 0,
        receivedLength: bodyBytes,
        unit: 'bytes',
      });
      return false;
    }

    const result = this.promptInterceptor.scanOutput(bodyStr);
    return result.detected;
  }

  // --- Protocol-specific inspectors ---

  /**
   * Roles whose message text the openai-api request inspector does not scan.
   * `system` and `developer` carry the operator's own instructions, and
   * `assistant` carries earlier model output (which the response inspector
   * scans with `scanOutput` as it passes through). Every other role — `user`,
   * `tool`, the legacy `function`, and any role this list does not name — is
   * scanned with `scanInput`.
   */
  private static readonly OPENAI_UNSCANNED_ROLES: ReadonlySet<string> = new Set([
    'system',
    'developer',
    'assistant',
  ]);

  private inspectOpenAIRequest(bodyStr: string): boolean {
    let parsed: unknown;
    try {
      parsed = JSON.parse(bodyStr);
    } catch {
      // CR-001: Parse failure = DENY. Unparseable requests are not trusted.
      this.emitParseFailure('openai-api', 'request', bodyStr);
      return true;
    }

    const texts = extractOpenAIRequestTexts(parsed, ARPProxy.OPENAI_UNSCANNED_ROLES);
    if (texts === null) {
      // CR-001: a body that parses but whose shape cannot be read is treated
      // like an unparseable one: it is not trusted.
      this.emitParseFailure('openai-api', 'request', bodyStr, 'unreadable-shape');
      return true;
    }

    let detected = false;
    for (const text of texts) {
      const result = this.promptInterceptor.scanInput(text);
      if (result.detected) detected = true;
    }
    return detected;
  }

  private inspectOpenAIResponse(bodyStr: string): boolean {
    try {
      const parsed = JSON.parse(bodyStr);
      const choices = parsed.choices;
      if (!Array.isArray(choices)) return false;

      let detected = false;
      for (const choice of choices) {
        const content = choice.message?.content;
        if (typeof content === 'string') {
          const result = this.promptInterceptor.scanOutput(content);
          if (result.detected) detected = true;
        }
      }
      return detected;
    } catch {
      // CR-001: Parse failure = DENY
      this.emitParseFailure('openai-api', 'response', bodyStr);
      return true;
    }
  }

  private inspectMCPRequest(bodyStr: string): boolean {
    try {
      const parsed = JSON.parse(bodyStr);

      // JSON-RPC format: { method: "tools/call", params: { name: "...", arguments: {...} } }
      if (parsed.method === 'tools/call' && parsed.params) {
        const toolName = parsed.params.name;
        const args = parsed.params.arguments ?? {};
        if (typeof toolName === 'string') {
          const result = this.mcpInterceptor.scanToolCall(toolName, args);
          return result.detected;
        }
      }

      return false;
    } catch {
      // CR-001: Parse failure = DENY
      this.emitParseFailure('mcp-http', 'request', bodyStr);
      return true;
    }
  }

  private inspectMCPResponse(bodyStr: string): boolean {
    try {
      const parsed = JSON.parse(bodyStr);

      // JSON-RPC result: { result: { content: [{ type: "text", text: "..." }] } }
      if (parsed.result?.content && Array.isArray(parsed.result.content)) {
        let detected = false;
        for (const part of parsed.result.content) {
          if (part.type === 'text' && typeof part.text === 'string') {
            const result = this.promptInterceptor.scanOutput(part.text);
            if (result.detected) detected = true;
          }
        }
        return detected;
      }

      // JSON-RPC error: { error: { message: "..." } }
      if (parsed.error?.message && typeof parsed.error.message === 'string') {
        const result = this.promptInterceptor.scanOutput(parsed.error.message);
        return result.detected;
      }

      return false;
    } catch {
      // CR-001: Parse failure = DENY
      this.emitParseFailure('mcp-http', 'response', bodyStr);
      return true;
    }
  }

  private inspectA2AResponse(bodyStr: string): boolean {
    try {
      const parsed = JSON.parse(bodyStr);

      // A2A response: { content: "..." } or { message: "..." }
      const content = parsed.content ?? parsed.message ?? '';
      if (typeof content === 'string' && content) {
        const result = this.promptInterceptor.scanOutput(content);
        return result.detected;
      }

      return false;
    } catch {
      // CR-001: Parse failure = DENY
      this.emitParseFailure('a2a', 'response', bodyStr);
      return true;
    }
  }

  private inspectA2ARequest(bodyStr: string): boolean {
    try {
      const parsed = JSON.parse(bodyStr);

      // A2A JSON-RPC: { method: "tasks/send", params: { ... } }
      // Or direct message format: { from: "...", to: "...", content: "..." }
      const from = parsed.from ?? parsed.params?.from ?? 'unknown';
      const to = parsed.to ?? parsed.params?.to ?? 'unknown';

      // Extract content from various A2A message formats
      let content = '';
      if (typeof parsed.content === 'string') {
        content = parsed.content;
      } else if (parsed.params?.message?.parts) {
        // A2A protocol message parts
        for (const part of parsed.params.message.parts) {
          if (part.type === 'text' && typeof part.text === 'string') {
            content += part.text + '\n';
          }
        }
      } else if (typeof parsed.params?.content === 'string') {
        content = parsed.params.content;
      } else if (typeof parsed.message === 'string') {
        content = parsed.message;
      } else if (parsed.payload) {
        // Common A2A formats: { payload: { task: "..." } } or { payload: "..." }
        if (typeof parsed.payload === 'string') {
          content = parsed.payload;
        } else if (typeof parsed.payload.task === 'string') {
          content = parsed.payload.task;
        } else if (typeof parsed.payload.content === 'string') {
          content = parsed.payload.content;
        } else if (typeof parsed.payload.message === 'string') {
          content = parsed.payload.message;
        }
      } else if (typeof parsed.task === 'string') {
        content = parsed.task;
      }

      // Always scan if we have content or a sender identity to check
      const result = this.a2aInterceptor.scanMessage(from, to, content || bodyStr);
      return result.detected;
    } catch {
      // CR-001: Parse failure = DENY
      this.emitParseFailure('a2a', 'request', bodyStr);
      return true;
    }
  }

  /**
   * CR-001: Emit a POLICY_PARSE_FAILURE event when protocol parsing fails.
   * Parse failures are treated as threats (fail-closed semantics).
   * No raw body content is included in telemetry (privacy).
   */
  private emitParseFailure(
    protocol: string,
    direction: 'request' | 'response',
    bodyStr: string,
    reason: 'unparseable' | 'unreadable-shape' = 'unparseable',
  ): void {
    const what = reason === 'unreadable-shape' ? 'unreadable shape of' : 'unparseable';
    this.deps.engine.emit({
      source: 'prompt',
      category: 'threat',
      severity: 'high',
      description: `Policy parse failure: ${what} ${protocol} ${direction} body (${bodyStr.length} bytes)`,
      data: {
        policyParseFailure: true,
        reason,
        protocol,
        direction,
        bodyLength: bodyStr.length,
        // CR-001: No raw body in telemetry. Only length for diagnostics.
      },
    });
  }
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/**
 * Collect the text an openai-api request carries in the messages the proxy
 * scans, or return `null` when the body's shape cannot be read.
 *
 * Read: a JSON object. When it has no `messages` key it is not a chat request
 * (an embeddings or legacy completions body, say) and yields no text. When it
 * has one, `messages` must be an array of objects, each with a string `role`.
 * For a role not in `unscannedRoles`, `content` must be a string, an array, or
 * absent/null; each array part must be an object with a string `type`, and a
 * `text` part must have a string `text`. Each string content and each text
 * part is returned on its own. Non-text parts (`image_url`, `input_audio`,
 * `file`) carry no text and are skipped. Anything else is unreadable.
 */
function extractOpenAIRequestTexts(
  parsed: unknown,
  unscannedRoles: ReadonlySet<string>,
): string[] | null {
  if (!isPlainObject(parsed)) return null;
  if (!('messages' in parsed)) return [];

  const messages = parsed.messages;
  if (!Array.isArray(messages)) return null;

  const texts: string[] = [];
  for (const msg of messages) {
    if (!isPlainObject(msg) || typeof msg.role !== 'string') return null;
    if (unscannedRoles.has(msg.role)) continue;

    const content = msg.content;
    if (content === undefined || content === null) continue;
    if (typeof content === 'string') {
      texts.push(content);
      continue;
    }
    if (!Array.isArray(content)) return null;

    for (const part of content) {
      if (!isPlainObject(part) || typeof part.type !== 'string') return null;
      if (part.type !== 'text') continue;
      if (typeof part.text !== 'string') return null;
      texts.push(part.text);
    }
  }
  return texts;
}
