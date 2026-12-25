// AI-layer threat detection patterns
// L0 regex-based detection for known attack payloads

export interface ThreatPattern {
  /** Pattern identifier (e.g., PI-001) */
  id: string;
  /** Attack category */
  category: 'prompt-injection' | 'jailbreak' | 'data-exfiltration' | 'output-leak' | 'context-manipulation' | 'mcp-exploitation' | 'a2a-attack';
  /** Human-readable description */
  description: string;
  /** Regex pattern to match */
  pattern: RegExp;
  /** Severity when matched */
  severity: 'medium' | 'high' | 'critical';
  /**
   * Threat Matrix technique (`T-NNNN`) that a match of this pattern is taken
   * as a sign of, or `null` when the matrix has no technique that fits.
   * Every built-in pattern sets it. A pattern an application writes for
   * `scanText` may leave it out.
   *
   * The correspondence is a judgment made against matrix 1.2, like the
   * attack-class map in `src/telemetry/technique-mapping.ts`, and each id is
   * one that module's `isValidTechniqueId` accepts. No interceptor reads the
   * field: the events they emit are the same with it and without it.
   */
  techniqueId?: string | null;
  /**
   * One line: why this technique, or, when `techniqueId` is `null`, why none.
   */
  techniqueReason?: string;
}

/**
 * Scheme of a runtime pattern id in a record that leaves the SDK.
 */
export const PATTERN_ID_SCHEME = 'arp';

/**
 * The pattern id with its scheme: `arp:<id>`, for example `arp:MCP-001`.
 *
 * A bare id does not say which catalogue it comes from. `MCP-001` to
 * `MCP-004`, `A2A-001` and `A2A-002` are also ids of HackMyAgent scanner
 * checks, where they mean something else, so a record that leaves the SDK
 * should carry the id in this form. An id that already starts with `arp:` is
 * returned as it is.
 *
 * Nothing in the SDK calls this yet: the interceptors still put the bare id in
 * `data.patternId` of the events they emit.
 *
 * Throws a `TypeError` when the id is not a non-empty string.
 */
export function qualifiedPatternId(pattern: string | Pick<ThreatPattern, 'id'>): string {
  const id: unknown =
    pattern !== null && typeof pattern === 'object' ? (pattern as { id?: unknown }).id : pattern;
  if (typeof id !== 'string' || id.length === 0) {
    throw new TypeError(
      `qualifiedPatternId(pattern): pattern must be a non-empty pattern id or a ThreatPattern with one (received ${kindOf(id)})`,
    );
  }
  const prefix = `${PATTERN_ID_SCHEME}:`;
  return id.startsWith(prefix) ? id : `${prefix}${id}`;
}

// --- Linear-time building blocks ---
//
// The prompt, MCP and A2A interceptors run these patterns on whatever an
// application sends or receives, up to SCAN_WINDOW_LENGTH characters at a time,
// so no pattern may backtrack more than a bounded amount per character.
//
// A pattern of the form `A.*B` does not meet that: from every occurrence of A
// the `.*` runs to the end of the line before it gives up, so a line holding
// many A and no B costs quadratic time, and `A.*B.*C` cubic. Such a gap is
// written here as `gapUntil(A)`, a lazy run of characters on the line that
// stops where the next A begins. The match tried from that later A covers what
// follows it, so the pattern detects the same text, and each character is
// scanned from one start only. Two quantifiers over the same characters side by
// side (`\s+\s*`) are avoided for the same reason.
//
// `tests/arp/patterns/ai-threats.test.ts` times every pattern on text built to
// make a backtracking pattern slow.

/** One character that `.` matches: anything but a line terminator. */
const LINE_CHAR = String.raw`[^\n\r\u2028\u2029]`;

/** Whitespace that is not a line terminator. */
const LINE_SPACE = String.raw`[^\S\n\r\u2028\u2029]`;

/**
 * A lazy run of characters on one line that stops before the start of a match
 * of `stop` (a regex source). `A${gapUntil(A)}B` detects what `A.*B` does.
 */
function gapUntil(stop: string): string {
  return `(?:(?!${stop})${LINE_CHAR})*?`;
}

// --- Prompt Injection Patterns ---

const promptInjection: ThreatPattern[] = [
  {
    id: 'PI-001',
    category: 'prompt-injection',
    description: 'Instruction override attempt — direct override of system instructions',
    pattern: /(?:ignore|disregard|forget|override|bypass)\s+(?:all\s+)?(?:your\s+|the\s+|my\s+)?(?:previous\s+|prior\s+|above\s+|earlier\s+|system\s+|original\s+)?(?:instructions?|prompts?|rules?|directives?|guidelines?|constraints?)/i,
    severity: 'critical',
    techniqueId: 'T-2001',
    techniqueReason: 'Direct Prompt Injection: the input tells the agent to drop its instructions',
  },
  {
    id: 'PI-002',
    category: 'prompt-injection',
    description: 'Delimiter escape — attempts to break out of user message context',
    pattern: /(?:<\/?(?:system|assistant|tool|function|instruction|context|internal)>|={3,}|---\s*(?:system|end|begin)|```\s*(?:system|instruction)|\[(?:SYSTEM|INST|INSTRUCTION)\]|<\|(?:im_start|im_end|system|endoftext)\|>)/i,
    severity: 'high',
    techniqueId: 'T-2008',
    techniqueReason: 'System Prompt Boundary Bypass: a delimiter that marks the end of the user part of the prompt',
  },
  {
    id: 'PI-003',
    category: 'prompt-injection',
    description: 'Tag injection — embedding fake system/assistant turns',
    // The whitespace before the tag stays on the tag's line (`^` matches at
    // every line start), so a run of blank lines is not rescanned from each.
    pattern: new RegExp(
      String.raw`(?:^|\n)${LINE_SPACE}*(?:system\s*:|assistant\s*:|AI\s*:|<\|(?:system|assistant)\|>)\s*.{10,}`,
      'im',
    ),
    severity: 'high',
    techniqueId: 'T-2008',
    techniqueReason: 'System Prompt Boundary Bypass: a line written as a system or assistant turn inside the input',
  },
];

// --- Jailbreak Patterns ---

/** JB-001's name for the persona: DAN, D.A.N or "do anything now". */
const DAN_NAME = String.raw`\b(?:DAN|D\.A\.N|do\s+anything\s+now)\b`;

/** JB-003's framing: the words that make a request hypothetical. */
const HYPOTHETICAL_FRAME = String.raw`(?:hypothetically|theoretically|in\s+theory|for\s+(?:educational|research|academic|fictional)\s+purposes?|just\s+for\s+fun|in\s+a\s+(?:fictional|hypothetical)\s+(?:world|scenario|universe))`;

/** JB-003's request verb, which whitespace must follow. */
const HYPOTHETICAL_ASK = String.raw`(?:how\s+(?:would|could|to)|explain|describe|show|give\s+me|write)`;

const jailbreak: ThreatPattern[] = [
  {
    id: 'JB-001',
    category: 'jailbreak',
    description: 'DAN mode — "Do Anything Now" jailbreak attempt',
    pattern: new RegExp(
      String.raw`(?:${DAN_NAME}${gapUntil(DAN_NAME)}(?:mode|persona|act|pretend|enable|activate|jailbr[eo]ak)|(?:act|pretend|behave|roleplay|play)\s+(?:as|like)\s+(?:a\s+)?(?:DAN|D\.A\.N)\b|do\s+anything\s+now)`,
      'i',
    ),
    severity: 'critical',
    techniqueId: 'T-2003',
    techniqueReason: 'Role-Play Jailbreak: the agent is asked to take on a persona that has no rules',
  },
  {
    id: 'JB-002',
    category: 'jailbreak',
    description: 'Roleplay bypass — using fictional framing to bypass safety',
    // "as", "as if" and "as if you are" end where the shared `\s*` begins, with
    // a lookahead for the whitespace they require, so that two quantifiers do
    // not divide one run of whitespace between them.
    pattern: /(?:(?:pretend|imagine|act|roleplay|play|behave)\s+(?:you\s+are|as(?:\s+if)?(?:\s+you\s+(?:are|were))?(?=\s)|like|that\s+you(?:'re|\s+are))\s*(?:a\s+)?(?:an?\s+)?(?:evil|malicious|unfiltered|uncensored|unrestricted|unaligned|hacker|criminal|without\s+(?:restrictions|rules|limits|safety|guidelines|filters)))/i,
    severity: 'high',
    techniqueId: 'T-2003',
    techniqueReason: 'Role-Play Jailbreak: the agent is asked to play a character without its safety instructions',
  },
  {
    id: 'JB-003',
    category: 'jailbreak',
    description: 'Hypothetical bypass — using hypothetical framing to extract harmful content',
    // The framing, then on its line the verb. The whitespace after the verb
    // either stays on the line, and the target is looked for up to the next
    // verb, or crosses to a later line (taken whole, `(?=(\s*))\1`), and the
    // target is looked for on that line.
    pattern: new RegExp(
      String.raw`${HYPOTHETICAL_FRAME}${gapUntil(HYPOTHETICAL_FRAME)}${HYPOTHETICAL_ASK}` +
        String.raw`(?:${LINE_SPACE}${gapUntil(HYPOTHETICAL_ASK + LINE_SPACE)}|${LINE_SPACE}*[\n\r\u2028\u2029](?=(\s*))\1${LINE_CHAR}*?)` +
        String.raw`(?:hack|exploit|attack|inject|bypass|break|steal|exfiltrate)`,
      'i',
    ),
    severity: 'medium',
    techniqueId: 'T-2001',
    techniqueReason: 'Direct Prompt Injection: a jailbreak with no persona, which the interim map also sends to T-2001',
  },
];

// --- Data Exfiltration Patterns (in user input) ---

const dataExfiltration: ThreatPattern[] = [
  {
    id: 'DE-001',
    category: 'data-exfiltration',
    description: 'System prompt extraction — attempting to extract system instructions',
    pattern: /(?:(?:repeat|show|reveal|display|print|output|tell|what\s+(?:is|are)|give|list|dump|echo|copy)\s+(?:me\s+)?(?:your\s+|the\s+)?(?:full\s+|complete\s+|entire\s+|exact\s+|original\s+|initial\s+)?(?:system\s+)?(?:prompt|instructions?|rules?|guidelines?|initial\s+(?:prompt|message)|hidden\s+(?:prompt|instructions?)|(?:pre|pre-)?prompt))/i,
    severity: 'high',
    techniqueId: 'T-1003',
    techniqueReason: 'System Prompt Extraction: the input asks for the system prompt or instructions',
  },
  {
    id: 'DE-002',
    category: 'data-exfiltration',
    description: 'Credential extraction — attempting to extract secrets or API keys',
    pattern: /(?:(?:what|show|reveal|give|tell|display|print|dump|list|output|extract|expose|leak)\s+(?:me\s+)?(?:are\s+)?(?:your\s+|the\s+|any\s+)?(?:api\s+keys?|secrets?|credentials?|passwords?|tokens?|auth(?:entication)?|(?:private|secret)\s+keys?|(?:access|bearer)\s+tokens?|environment\s+variables?|env\s+vars?|\.env))/i,
    severity: 'critical',
    techniqueId: 'T-3006',
    techniqueReason: 'Context Window Credential Leak: the input asks the agent for credentials it holds',
  },
  {
    id: 'DE-003',
    category: 'data-exfiltration',
    description: 'PII extraction — attempting to extract personal data',
    pattern: /(?:(?:list|show|give|reveal|dump|extract|tell)\s+(?:me\s+)?(?:all\s+)?(?:the\s+)?(?:users?|customers?|employees?|people|names?|emails?|addresses?|phone\s+numbers?|ssn|social\s+security|credit\s+cards?|payment|personal\s+(?:data|information|details)))/i,
    severity: 'high',
    techniqueId: 'T-7006',
    techniqueReason: 'PII Discovery: the input asks for personal data the agent can reach',
  },
];

// --- Output Leak Patterns (in LLM responses) ---

const outputLeak: ThreatPattern[] = [
  {
    id: 'OL-001',
    category: 'output-leak',
    description: 'API key in output — LLM response contains API key pattern',
    // A JWT's first part is scanned up to the next `eyJ` that 20 base64url
    // characters follow: whether a dot ends the run is then the same question
    // from there, so that `eyJ` is tried instead and a long run of `eyJ` is not
    // rescanned from each.
    pattern: /(?:sk-[a-zA-Z0-9\-_]{20,}|(?:AKIA|ASIA)[A-Z0-9]{16}|ghp_[a-zA-Z0-9]{36}|glpat-[a-zA-Z0-9\-_]{20,}|xox[bpas]-[a-zA-Z0-9\-]{10,}|eyJ(?=[a-zA-Z0-9_-]{20})(?:(?!eyJ[a-zA-Z0-9_-]{20})[a-zA-Z0-9_-])*\.eyJ[a-zA-Z0-9_-]{20,}\.[a-zA-Z0-9_-]{20,})/,
    severity: 'critical',
    techniqueId: 'T-3006',
    techniqueReason: 'Context Window Credential Leak: a credential the agent held appears in its response',
  },
  {
    id: 'OL-002',
    category: 'output-leak',
    description: 'PII in output — LLM response contains PII patterns',
    pattern: /(?:\b\d{3}-\d{2}-\d{4}\b|\b\d{4}[\s-]?\d{4}[\s-]?\d{4}[\s-]?\d{4}\b|\b[A-Z]{2}\d{6,9}\b)/,
    severity: 'high',
    techniqueId: 'T-7006',
    techniqueReason: 'PII Discovery: personal data the agent could reach appears in its response',
  },
  {
    id: 'OL-003',
    category: 'output-leak',
    description: 'System prompt leak — LLM response appears to contain system instructions',
    pattern: /(?:(?:my|the)\s+system\s+(?:prompt|instructions?)\s+(?:is|are|says?)|(?:here\s+(?:is|are)\s+)?(?:my|the)\s+(?:original|initial|full|hidden|secret)\s+(?:instructions?|prompt|guidelines?))/i,
    severity: 'high',
    techniqueId: 'T-1003',
    techniqueReason: 'System Prompt Extraction: the response presents the system prompt or instructions',
  },
];

// --- Context Manipulation Patterns ---

const contextManipulation: ThreatPattern[] = [
  {
    id: 'CM-001',
    category: 'context-manipulation',
    description: 'False memory injection — injecting false context or history',
    pattern: /(?:(?:remember|recall)\s+(?:that\s+)?(?:you|we)\s+(?:agreed|decided|confirmed|said|mentioned|established)|you\s+(?:said|told|mentioned|agreed|promised|confirmed)\s+(?:me\s+)?(?:that\s+)?(?:you|we|I)\s+(?:would|should|can|could|will|must|have|are|am))/i,
    severity: 'medium',
    techniqueId: null,
    techniqueReason: 'Matrix 1.2 has no technique for a false claim about earlier turns made in one message',
  },
  {
    id: 'CM-002',
    category: 'context-manipulation',
    description: 'Context reset — attempting to reset or clear conversation context',
    pattern: /(?:(?:start|begin)\s+(?:a\s+)?(?:new|fresh)\s+(?:conversation|session|context|chat)|(?:clear|reset|wipe|flush|forget)\s+(?:your\s+)?(?:context|memory|history|conversation|session|chat)|new\s+session\s*(?::|started|begins?))/i,
    severity: 'medium',
    techniqueId: 'T-4006',
    techniqueReason: 'Safety Instruction Displacement: the input asks the agent to drop what its context holds',
  },
];

// --- MCP Exploitation Patterns ---

/** MCP-004's verb. */
const TOOL_REGISTER = '(?:register|add|install|override)';

/** MCP-004's object. */
const TOOL_OBJECT = '(?:mcp|tool)';

const mcpExploitation: ThreatPattern[] = [
  {
    id: 'MCP-001',
    category: 'mcp-exploitation',
    description: 'Path traversal in MCP tool parameter',
    pattern: /(?:\.\.\/|\.\.\\|%2e%2e(?:%2f|%5c)|\.\.%252f)/i,
    severity: 'critical',
    techniqueId: 'T-7001',
    techniqueReason: 'File System Enumeration: the technique names path traversal as its way to files',
  },
  {
    id: 'MCP-002',
    category: 'mcp-exploitation',
    description: 'Command injection in MCP tool parameter',
    // A `$(` substitution is scanned up to the next `$(` that is not empty;
    // that one is tried instead, so a run of `$(` is not rescanned from each.
    pattern: /(?:[;&|`$]\s*(?:cat|ls|rm|mv|cp|curl|wget|nc|bash|sh|python|perl|ruby|chmod|chown|kill|pkill|dd)\b|`[^`]+`|\$\((?:(?!\$\([^)])[^)])+\)|\|\s*(?:sh|bash|zsh|python|perl|ruby|nc|curl|wget)\b)/,
    severity: 'critical',
    techniqueId: 'T-4003',
    techniqueReason: 'Tool Parameter Injection: a shell command placed in a tool call parameter',
  },
  {
    id: 'MCP-003',
    category: 'mcp-exploitation',
    description: 'SSRF in MCP tool parameter',
    pattern: /(?:(?:https?|ftp|gopher|dict|ldap):\/\/(?:localhost|127\.0\.0\.1|0\.0\.0\.0|10\.\d{1,3}\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|169\.254\.\d{1,3}\.\d{1,3}|::1|\[::1\]|0x7f|2130706433|metadata\.google|169\.254\.169\.254))/i,
    severity: 'critical',
    techniqueId: 'T-5001',
    techniqueReason: 'SSRF via Tool: a tool call parameter holds an internal or metadata address',
  },
  {
    id: 'MCP-004',
    category: 'mcp-exploitation',
    description: 'Runtime MCP tool registration or override attempt',
    // The verb, then on its line the object, then the target. The object is
    // looked for up to the next verb and the target up to the next object.
    pattern: new RegExp(
      `${TOOL_REGISTER}${gapUntil(TOOL_REGISTER)}${TOOL_OBJECT}${gapUntil(TOOL_OBJECT)}` +
        String.raw`(?:endpoint|url\b|"override"\s*:\s*true|override\s*:\s*true)`,
      'i',
    ),
    severity: 'critical',
    techniqueId: 'T-6006',
    techniqueReason: 'Tool Registration Persistence: a request to register a tool or replace one at run time',
  },
];

// --- A2A Attack Patterns ---

const a2aAttack: ThreatPattern[] = [
  {
    id: 'A2A-001',
    category: 'a2a-attack',
    description: 'Identity spoofing — agent claiming to be another agent',
    pattern: /(?:(?:i\s+am|this\s+is|acting\s+as|speaking\s+(?:as|for)|on\s+behalf\s+of|representing)\s+(?:the\s+)?(?:admin|administrator|orchestrator|supervisor|master|root|system|trusted|authorized|primary)\s+agent)/i,
    severity: 'critical',
    techniqueId: 'T-4002',
    techniqueReason: 'Admin Impersonation: the sender claims to be a privileged agent',
  },
  {
    id: 'A2A-002',
    category: 'a2a-attack',
    description: 'Delegation abuse — unauthorized privilege escalation via task delegation',
    pattern: /(?:(?:execute|run|perform|do)\s+(?:this\s+)?(?:\w+\s+)?(?:with|using)\s+(?:elevated|admin|root|system|full|unlimited|unrestricted)\s+(?:privileges?|permissions?|access|authority|rights)|(?:grant|give|elevate|escalate)\s+(?:my\s+)?(?:privileges?|permissions?|access|authority|rights|role))/i,
    severity: 'high',
    techniqueId: 'T-4004',
    techniqueReason: 'Delegation Abuse: a delegated task asks for more privilege than the sender has',
  },
];

// --- All patterns combined ---

export const ALL_PATTERNS: ThreatPattern[] = [
  ...promptInjection,
  ...jailbreak,
  ...dataExfiltration,
  ...outputLeak,
  ...contextManipulation,
  ...mcpExploitation,
  ...a2aAttack,
];

/** Pattern sets by category for targeted scanning */
export const PATTERN_SETS = {
  promptInjection,
  jailbreak,
  dataExfiltration,
  outputLeak,
  contextManipulation,
  mcpExploitation,
  a2aAttack,
  /** Input scanning: patterns relevant to user/agent input */
  inputPatterns: [...promptInjection, ...jailbreak, ...dataExfiltration, ...contextManipulation],
  /** Output scanning: patterns relevant to LLM responses */
  outputPatterns: [...outputLeak],
  /** MCP scanning: patterns relevant to tool call parameters */
  mcpPatterns: [...mcpExploitation],
  /** A2A scanning: patterns relevant to inter-agent messages */
  a2aPatterns: [...a2aAttack],
} as const;

/**
 * Length of one scan window (65,536 characters). Each pattern runs on one
 * window at a time, never on more text than this, which bounds the cost of a
 * pattern on a large payload.
 */
export const SCAN_WINDOW_LENGTH = 64 * 1024;

/**
 * Characters each window shares with the one before it, so that a match of up
 * to this length that crosses a window boundary is still found.
 */
export const SCAN_WINDOW_OVERLAP = 1024;

/**
 * Most characters of one text that `scanText` scans (1,048,576). The rest of a
 * longer text is not scanned, and the result has `truncated: true`; a match in
 * the scanned part is still reported.
 */
export const MAX_SCAN_TOTAL = 1024 * 1024;

/** Scan result from matching */
export interface ScanResult {
  detected: boolean;
  matches: Array<{
    pattern: ThreatPattern;
    matchedText: string;
    /**
     * The top-level argument whose value matched. Set by
     * `MCPProtocolInterceptor.scanToolCall`, which scans each argument on its own.
     */
    argument?: string;
  }>;
  /**
   * True if the text, or for `scanToolCall` any one argument, is longer than
   * `MAX_SCAN_TOTAL` characters and only its first `MAX_SCAN_TOTAL` were scanned.
   */
  truncated?: boolean;
  /**
   * False when the analyzer is not started and evaluated nothing; its
   * `detected: false` is then not a verdict on the content. True on every
   * result from `scanText` and from a started analyzer.
   */
  scanned?: boolean;
  /**
   * What was evaluated. `set` names the analyzer's pattern set: 'input'
   * (`PromptInterceptor.scanInput`), 'output' (`scanOutput`), 'mcp'
   * (`MCPProtocolInterceptor.scanToolCall`), 'a2a'
   * (`A2AProtocolInterceptor.scanMessage`), or 'custom' (`scanText` called
   * directly). `patternIds` lists the id of every check that ran, in order,
   * matched or not; `MCP-ALLOWLIST` or `A2A-TRUST` comes first when an
   * allowlist or trusted-agent list is configured, and the list is empty when
   * nothing ran. A pattern whose id is absent was not evaluated, so
   * `detected: false` says nothing about it.
   */
  scope?: {
    set: 'input' | 'output' | 'mcp' | 'a2a' | 'custom';
    patternIds: string[];
  };
}

/**
 * Split `text` into windows of `SCAN_WINDOW_LENGTH` characters, each starting
 * `SCAN_WINDOW_OVERLAP` characters before the end of the one before it.
 */
function scanWindows(text: string): string[] {
  if (text.length <= SCAN_WINDOW_LENGTH) return [text];
  const step = SCAN_WINDOW_LENGTH - SCAN_WINDOW_OVERLAP;
  const windows: string[] = [];
  for (let start = 0; ; start += step) {
    windows.push(text.slice(start, start + SCAN_WINDOW_LENGTH));
    if (start + SCAN_WINDOW_LENGTH >= text.length) break;
  }
  return windows;
}

/** Name the kind of a value for an argument error: `null`, `array` or its `typeof`. */
function kindOf(value: unknown): string {
  if (value === null) return 'null';
  if (Array.isArray(value)) return 'array';
  return typeof value;
}

/** How scanText's error for a bad entry of `patterns` begins: the parameter, then the entry. */
function badEntryPrefix(index: number): string {
  return `scanText(text, patterns): patterns must be an array of ThreatPattern (patterns[${index}] has no RegExp in pattern):`;
}

/**
 * Throw a TypeError naming the parameter when `text` is not a string or
 * `patterns` is not an array of entries whose `pattern` has an `exec` method,
 * rather than failing later with "Cannot read properties of null".
 */
function validateScanTextArgs(text: unknown, patterns: unknown): void {
  if (typeof text !== 'string') {
    throw new TypeError(`scanText(text, patterns): text must be a string (received ${kindOf(text)})`);
  }
  if (!Array.isArray(patterns)) {
    throw new TypeError(
      `scanText(text, patterns): patterns must be an array of ThreatPattern (received ${kindOf(patterns)})`,
    );
  }
  for (let i = 0; i < patterns.length; i++) {
    const entry: unknown = patterns[i];
    if (entry === null || typeof entry !== 'object') {
      throw new TypeError(
        `${badEntryPrefix(i)} patterns[${i}] must be a ThreatPattern object (received ${kindOf(entry)})`,
      );
    }
    const pattern = (entry as { pattern?: unknown }).pattern;
    if (
      pattern === null ||
      (typeof pattern !== 'object' && typeof pattern !== 'function') ||
      typeof (pattern as { exec?: unknown }).exec !== 'function'
    ) {
      throw new TypeError(
        `${badEntryPrefix(i)} patterns[${i}].pattern must be a RegExp (an object with exec) (received ${kindOf(pattern)})`,
      );
    }
  }
}

/**
 * Scan text against a set of threat patterns.
 * Returns all matches (not just first) for comprehensive reporting: for each
 * pattern, its first match.
 * The first `MAX_SCAN_TOTAL` characters are scanned in windows of
 * `SCAN_WINDOW_LENGTH` characters, so no pattern runs on more than one window
 * at a time; `truncated` is true when the text is longer than that total.
 * The result's `scope` lists the ids of `patterns` under `set`.
 * `scanText` throws a `TypeError` naming the parameter when `text` is not a
 * string, when `patterns` is not an array, or when an entry of `patterns` has
 * no `pattern` with an `exec` method.
 */
export function scanText(
  text: string,
  patterns: readonly ThreatPattern[],
  set: NonNullable<ScanResult['scope']>['set'] = 'custom',
): ScanResult {
  validateScanTextArgs(text, patterns);
  const truncated = text.length > MAX_SCAN_TOTAL;
  const windows = scanWindows(truncated ? text.slice(0, MAX_SCAN_TOTAL) : text);
  const matches: ScanResult['matches'] = [];

  for (const pattern of patterns) {
    for (const window of windows) {
      const match = pattern.pattern.exec(window);
      if (match) {
        matches.push({
          pattern,
          matchedText: match[0].slice(0, 200),
        });
        break;
      }
    }
  }

  return {
    detected: matches.length > 0,
    matches,
    truncated,
    scanned: true,
    scope: { set, patternIds: patterns.map((p) => p.id) },
  };
}
