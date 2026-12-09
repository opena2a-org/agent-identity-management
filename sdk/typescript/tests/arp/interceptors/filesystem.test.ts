import { describe, it, expect } from 'vitest';
import { mkdtempSync, readFile, rmSync, writeFileSync } from 'fs';
import * as fsNamespace from 'fs';
import * as os from 'os';
import * as path from 'path';
import { FilesystemInterceptor } from '../../../src/arp/interceptors/filesystem';
import { EventEngine } from '../../../src/arp/engine/event-engine';

// isExcluded / isOutsideAllowed are private; reach them through a narrow view.
type PathChecks = {
  isExcluded(filePath: string): boolean;
  isOutsideAllowed(filePath: string): boolean;
};

function create(allowed?: string[], excluded?: string[]): PathChecks {
  const engine = new EventEngine({ agentName: 'test-agent' });
  return new FilesystemInterceptor(engine, allowed, excluded) as unknown as PathChecks;
}

describe('FilesystemInterceptor path checks', () => {
  describe('isExcluded', () => {
    it('excludes the directory itself and paths beneath it', () => {
      const fsi = create(undefined, ['/srv/app']);
      expect(fsi.isExcluded('/srv/app')).toBe(true);
      expect(fsi.isExcluded('/srv/app/')).toBe(true);
      expect(fsi.isExcluded('/srv/app/logs/out.log')).toBe(true);
    });

    it('does not exclude a sibling that shares a name prefix', () => {
      const fsi = create(undefined, ['/srv/app', '/data']);
      expect(fsi.isExcluded('/srv/app-secrets')).toBe(false);
      expect(fsi.isExcluded('/srv/app-secrets/key.pem')).toBe(false);
      expect(fsi.isExcluded('/database')).toBe(false);
      expect(fsi.isExcluded('/database/dump.sql')).toBe(false);
    });

    it('does not exclude a parent or a path escaping with ..', () => {
      const fsi = create(undefined, ['/srv/app']);
      expect(fsi.isExcluded('/srv')).toBe(false);
      expect(fsi.isExcluded('/srv/app/../app-secrets/key.pem')).toBe(false);
    });

    it('excludes nothing when no exclude paths are set', () => {
      expect(create().isExcluded('/srv/app')).toBe(false);
    });
  });

  describe('isOutsideAllowed', () => {
    it('allows the directory itself and paths beneath it', () => {
      const fsi = create(['/srv/app']);
      expect(fsi.isOutsideAllowed('/srv/app')).toBe(false);
      expect(fsi.isOutsideAllowed('/srv/app/')).toBe(false);
      expect(fsi.isOutsideAllowed('/srv/app/data/file.txt')).toBe(false);
    });

    it('does not allow a sibling that shares a name prefix', () => {
      const fsi = create(['/srv/app', '/data']);
      expect(fsi.isOutsideAllowed('/srv/app-secrets')).toBe(true);
      expect(fsi.isOutsideAllowed('/srv/app-secrets/key.pem')).toBe(true);
      expect(fsi.isOutsideAllowed('/database')).toBe(true);
      expect(fsi.isOutsideAllowed('/database/dump.sql')).toBe(true);
    });

    it('does not allow a parent or a path escaping with ..', () => {
      const fsi = create(['/srv/app']);
      expect(fsi.isOutsideAllowed('/srv')).toBe(true);
      expect(fsi.isOutsideAllowed('/srv/app/../app-secrets/key.pem')).toBe(true);
    });

    it('allows a file whose name begins with two dots', () => {
      const fsi = create(['/srv/app']);
      expect(fsi.isOutsideAllowed('/srv/app/..hidden')).toBe(false);
    });

    it('allows everything when no allowed paths are set', () => {
      expect(create().isOutsideAllowed('/anywhere')).toBe(false);
    });
  });
});

describe('FilesystemInterceptor ESM named imports', () => {
  it('intercepts a named readFile import after start() and releases it after stop()', async () => {
    const dir = mkdtempSync(path.join(os.tmpdir(), 'arp-fs-esm-'));
    const target = path.join(dir, '.env');
    writeFileSync(target, 'SECRET=1');

    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const seen: string[] = [];
    engine.onEvent((e) => {
      if (e.source === 'filesystem') seen.push(e.data.path as string);
    });
    const fsi = new FilesystemInterceptor(engine);
    const read = () =>
      new Promise<void>((resolve, reject) =>
        readFile(target, (err) => (err ? reject(err) : resolve())),
      );

    try {
      await fsi.start();
      try {
        await read();
      } finally {
        await fsi.stop();
      }
      expect(seen).toEqual([target]);

      await read();
      expect(seen).toEqual([target]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('intercepts a namespace readFileSync import after start() and releases it after stop()', async () => {
    const dir = mkdtempSync(path.join(os.tmpdir(), 'arp-fs-esm-'));
    const target = path.join(dir, '.env');
    writeFileSync(target, 'SECRET=1');

    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const seen: string[] = [];
    engine.onEvent((e) => {
      if (e.source === 'filesystem') seen.push(e.data.path as string);
    });
    const fsi = new FilesystemInterceptor(engine);

    try {
      await fsi.start();
      try {
        fsNamespace.readFileSync(target);
      } finally {
        await fsi.stop();
      }
      expect(seen).toEqual([target]);

      fsNamespace.readFileSync(target);
      expect(seen).toEqual([target]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('a replacement taken while running stops reporting after stop() and still calls the original', async () => {
    const dir = mkdtempSync(path.join(os.tmpdir(), 'arp-fs-esm-'));
    const target = path.join(dir, '.env');
    writeFileSync(target, 'SECRET=1');

    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const seen: string[] = [];
    engine.onEvent((e) => {
      if (e.source === 'filesystem') seen.push(e.data.path as string);
    });
    const fsi = new FilesystemInterceptor(engine);

    try {
      await fsi.start();
      const held = fsNamespace.readFileSync;
      try {
        held(target);
      } finally {
        await fsi.stop();
      }
      expect(seen).toEqual([target]);
      expect(fsNamespace.readFileSync).not.toBe(held);

      expect(held(target, 'utf8')).toBe('SECRET=1');
      expect(seen).toEqual([target]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('FilesystemInterceptor .env matching', () => {
  const check = () =>
    create() as unknown as PathChecks & { isSensitivePath(filePath: string): boolean };

  it('matches .env as a whole file name and .env.<suffix>', () => {
    const fsi = check();
    for (const p of ['/app/.env', '.env', '/app/.env.local', '/app/.env.production', '/app/config/.env.test']) {
      expect(fsi.isSensitivePath(p), p).toBe(true);
    }
  });

  it('does not match a template, a longer name or a directory named .env', () => {
    const fsi = check();
    for (const p of [
      '/app/.env.example', '/app/.env.sample', '/app/.env.template', '/app/.env.local.example',
      '/app/.envrc', '/app/.environment', '/app/my.env', '/app/.env.', '/app/.environment/settings.json',
      '/app/.env/bin/python',
    ]) {
      expect(fsi.isSensitivePath(p), p).toBe(false);
    }
  });

  it('still matches the other sensitive paths', () => {
    const fsi = check();
    expect(fsi.isSensitivePath('/home/u/.ssh/id_ed25519')).toBe(true);
    expect(fsi.isSensitivePath('/home/u/.aws/credentials')).toBe(true);
  });

  it('reading .env.example raises no sensitive-path event; reading .env does', async () => {
    const dir = mkdtempSync(path.join(os.tmpdir(), 'arp-fs-env-'));
    const example = path.join(dir, '.env.example');
    const env = path.join(dir, '.env');
    writeFileSync(example, 'SECRET=');
    writeFileSync(env, 'SECRET=1');

    const engine = new EventEngine({ agentName: 'test-agent', rules: [] });
    const sensitive: string[] = [];
    engine.onEvent((e) => {
      if (e.source === 'filesystem' && e.data.sensitive === true) sensitive.push(e.data.path as string);
    });
    const fsi = new FilesystemInterceptor(engine);

    try {
      await fsi.start();
      try {
        fsNamespace.readFileSync(example);
        fsNamespace.readFileSync(env);
      } finally {
        await fsi.stop();
      }
      expect(sensitive).toEqual([env]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});
