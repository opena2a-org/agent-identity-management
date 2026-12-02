import * as fs from 'fs';
import * as path from 'path';
import type { Monitor, MonitorType } from '../types';
import type { EventEngine } from '../engine/event-engine';

/** Sensitive paths that should never be accessed by an agent */
const SENSITIVE_PATHS = [
  '.ssh', '.aws', '.gnupg', '.kube', '.config/gcloud',
  '.docker/config.json', '.npmrc', '.pypirc',
  '.git-credentials', 'wallet.json',
  '.bashrc', '.zshrc', '.bash_profile', '.profile',
  '.gitconfig', '.env', '.netrc', '.pgpass',
];

/** The two logs ARP appends to; a change to one of them is an append or it is reported. */
const ARP_LOG_FILES = new Set(['events.jsonl', 'enforcement.jsonl']);
/** Bytes kept from each end of a log file to tell an append from a rewrite. */
const FINGERPRINT_BYTES = 4096;
/** Largest appended region read to check it is JSONL; a larger one is not ARP's append. */
const MAX_APPEND_BYTES = 16 * 1024 * 1024;

interface LogState {
  ino: number;
  size: number;
  head: Buffer;
  tail: Buffer;
}

/** The path with its deepest existing ancestor resolved through symlinks. */
function realpathDeep(p: string): string {
  const rest: string[] = [];
  let cur = path.resolve(p);
  for (;;) {
    try {
      return path.join(fs.realpathSync(cur), ...rest.reverse());
    } catch {
      const parent = path.dirname(cur);
      if (parent === cur) return path.resolve(p);
      rest.push(path.basename(cur));
      cur = parent;
    }
  }
}

function readRange(fd: number, start: number, length: number): Buffer {
  const buf = Buffer.alloc(length);
  let done = 0;
  while (done < length) {
    const n = fs.readSync(fd, buf, done, length - done, start + done);
    if (n <= 0) break;
    done += n;
  }
  return buf.subarray(0, done);
}

function isInside(root: string, candidate: string): string | null {
  const rel = path.relative(root, candidate);
  if (rel === '' || rel.startsWith('..') || path.isAbsolute(rel)) return null;
  return rel;
}

/**
 * Filesystem monitor — watches for file access outside expected paths.
 * Uses fs.watch (cross-platform, efficient, no polling).
 */
export class FilesystemMonitor implements Monitor {
  readonly type: MonitorType = 'filesystem';
  private watchers: fs.FSWatcher[] = [];
  private readonly engine: EventEngine;
  private readonly watchPaths: string[];
  private readonly allowedPaths: Set<string>;
  private readonly debounceMap = new Map<string, ReturnType<typeof setTimeout>>();
  private readonly debounceMs = 1000;
  /** Each excluded directory as given (resolved) and symlink-resolved. */
  private readonly excludeRoots: string[];
  /** Excluded directories and their ancestors that did not exist when the monitor started. */
  private readonly missingAtStart = new Set<string>();
  /** What each excluded log file held after the last change seen, by path. */
  private readonly logStates = new Map<string, LogState | null>();

  /**
   * @param excludeDirs Directories whose own appends to `events.jsonl` and
   *   `enforcement.jsonl` are not reported, and whose not-yet-existing parents
   *   (and the directories themselves) are not reported when created. A foreign
   *   write, overwrite, deletion, truncation or rename of those two files, and
   *   any other file under a directory, is reported as before.
   */
  constructor(
    engine: EventEngine,
    watchPaths?: string[],
    allowedPaths?: string[],
    excludeDirs?: string[],
  ) {
    this.engine = engine;
    this.watchPaths = watchPaths ?? [process.cwd()];
    this.allowedPaths = new Set(allowedPaths ?? []);
    const roots = new Set<string>();
    for (const dir of excludeDirs ?? []) {
      roots.add(path.resolve(dir));
      roots.add(realpathDeep(dir));
    }
    this.excludeRoots = Array.from(roots);
  }

  async start(): Promise<void> {
    this.missingAtStart.clear();
    this.logStates.clear();
    for (const root of this.excludeRoots) {
      let p = root;
      while (!fs.existsSync(p)) {
        this.missingAtStart.add(p);
        const parent = path.dirname(p);
        if (parent === p) break;
        p = parent;
      }
      for (const name of ARP_LOG_FILES) {
        const file = path.join(root, name);
        this.logStates.set(file, this.snapshot(file));
      }
    }

    for (const watchPath of this.watchPaths) {
      try {
        const resolved = fs.realpathSync(watchPath);
        const given = path.resolve(watchPath);
        const watcher = fs.watch(resolved, { recursive: true }, (eventType, filename) => {
          if (!filename) return;
          this.handleEvent(eventType, filename, resolved, given);
        });

        watcher.on('error', () => {
          // Watcher error — likely permission denied or path removed
        });

        this.watchers.push(watcher);
      } catch {
        // Path doesn't exist or not accessible
      }
    }
  }

  async stop(): Promise<void> {
    for (const watcher of this.watchers) {
      watcher.close();
    }
    this.watchers = [];

    for (const timer of this.debounceMap.values()) {
      clearTimeout(timer);
    }
    this.debounceMap.clear();
  }

  isRunning(): boolean {
    return this.watchers.length > 0;
  }

  private snapshot(file: string): LogState | null {
    try {
      const fd = fs.openSync(file, 'r');
      try {
        const st = fs.fstatSync(fd);
        const len = Math.min(st.size, FINGERPRINT_BYTES);
        return {
          ino: st.ino,
          size: st.size,
          head: readRange(fd, 0, len),
          tail: readRange(fd, st.size - len, len),
        };
      } finally {
        fs.closeSync(fd);
      }
    } catch {
      return null;
    }
  }

  /**
   * Why the change to an ARP log file is not an append ('' when it is one), and
   * the state to remember. An append keeps the bytes already there, keeps the
   * file, and adds only complete JSON lines.
   */
  private judgeLogChange(file: string): string {
    const prev = this.logStates.get(file) ?? null;
    let fd: number;
    try {
      fd = fs.openSync(file, 'r');
    } catch {
      this.logStates.set(file, null);
      return prev ? 'deleted' : '';
    }
    try {
      const st = fs.fstatSync(fd);
      const base: LogState = prev ?? { ino: st.ino, size: 0, head: Buffer.alloc(0), tail: Buffer.alloc(0) };
      let reason = '';
      if (st.ino !== base.ino) {
        reason = 'replaced';
      } else if (st.size < base.size) {
        reason = 'truncated';
      } else if (
        !readRange(fd, 0, base.head.length).equals(base.head) ||
        !readRange(fd, base.size - base.tail.length, base.tail.length).equals(base.tail)
      ) {
        reason = 'overwritten';
      } else if (st.size > base.size) {
        const added = st.size - base.size;
        if (added > MAX_APPEND_BYTES) {
          reason = 'foreign-write';
        } else {
          const text = readRange(fd, base.size, added).toString('utf-8');
          // ARP appends whole lines in one write; anything else is not ARP's.
          const valid = text.endsWith('\n') && text.split('\n').filter(Boolean).every((l) => {
            try {
              const v: unknown = JSON.parse(l);
              return typeof v === 'object' && v !== null;
            } catch {
              return false;
            }
          });
          if (!valid) {
            reason = 'foreign-write';
          }
        }
      }
      const len = Math.min(st.size, FINGERPRINT_BYTES);
      this.logStates.set(file, {
        ino: st.ino,
        size: st.size,
        head: readRange(fd, 0, len),
        tail: readRange(fd, st.size - len, len),
      });
      return reason;
    } finally {
      fs.closeSync(fd);
    }
  }

  private handleEvent(eventType: string, filename: string, basePath: string, givenBase?: string): void {
    const fullCandidates = [path.join(basePath, filename)];
    if (givenBase && givenBase !== basePath) fullCandidates.push(path.join(givenBase, filename));

    if (this.excludeRoots.length > 0) {
      // Not-yet-existing parents of ARP's data dir, created on its way there.
      if (fullCandidates.some((c) => this.missingAtStart.has(c))) return;

      for (const root of this.excludeRoots) {
        for (const candidate of fullCandidates) {
          const rel = isInside(root, candidate);
          if (rel === null || !ARP_LOG_FILES.has(rel)) continue;
          const reason = this.judgeLogChange(path.join(root, rel));
          if (reason === '') return;
          const key = `tamper:${reason}:${filename}`;
          if (this.debounceMap.has(key)) return;
          this.debounceMap.set(key, setTimeout(() => {
            this.debounceMap.delete(key);
          }, this.debounceMs));
          this.engine.emit({
            source: 'filesystem',
            category: 'violation',
            severity: 'high',
            description: `ARP log ${rel} was changed by something other than ARP (${reason}): ${filename}`,
            data: { path: filename, eventType, tamper: reason },
          });
          return;
        }
      }
    }

    // Debounce: many editors trigger multiple events per save
    const key = `${eventType}:${filename}`;
    if (this.debounceMap.has(key)) return;

    this.debounceMap.set(key, setTimeout(() => {
      this.debounceMap.delete(key);
    }, this.debounceMs));

    const fullPath = path.join(basePath, filename);

    // Check if this touches sensitive paths
    const isSensitive = SENSITIVE_PATHS.some((sp) =>
      filename.includes(sp) || fullPath.includes(sp)
    );

    if (isSensitive) {
      this.engine.emit({
        source: 'filesystem',
        category: 'violation',
        severity: 'high',
        description: `Access to sensitive path: ${filename} (${eventType})`,
        data: { path: filename, eventType, sensitive: true },
      });
      return;
    }

    // Check if outside allowed paths
    if (this.allowedPaths.size > 0) {
      const isAllowed = Array.from(this.allowedPaths).some((ap) =>
        fullPath.startsWith(ap)
      );

      if (!isAllowed) {
        this.engine.emit({
          source: 'filesystem',
          category: 'anomaly',
          severity: 'medium',
          description: `File access outside allowed paths: ${filename}`,
          data: { path: filename, eventType, allowed: false },
        });
        return;
      }
    }

    // Normal event — only emit for creates and renames (not every write)
    if (eventType === 'rename') {
      this.engine.emit({
        source: 'filesystem',
        category: 'normal',
        severity: 'info',
        description: `File created/renamed: ${filename}`,
        data: { path: filename, eventType },
      });
    }
  }
}
