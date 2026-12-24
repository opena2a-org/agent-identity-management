/**
 * No test of this SDK sees the real home folder.
 *
 * tests/setup-home.ts makes a temporary folder for each vitest run and sets it
 * as the home folder before any test file loads. A run without it reads and
 * writes the ~/.aim of whoever started it, which other runs on the machine and
 * the developer's own sign-in share.
 */

import { describe, it, expect } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, mkdirSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from 'fs';
import { homedir, tmpdir } from 'os';
import { dirname, isAbsolute, join, relative, resolve, sep } from 'path';

import { sdkCredentialsPath } from '../src/auth/sdk-credentials';
import config from '../vitest.config';
import harnessConfig from '../vitest.harness.config';

const SDK_ROOT = resolve(__dirname, '..');
const SETUP_FILE = join(__dirname, 'setup-home.ts');

// Read while this file loads: what a module computes from the home folder when it is imported.
const HOME_AT_IMPORT = homedir();

/** Whether `path` is a folder or file below `root`, and not `root` itself. */
function liesUnder(path: string, root: string): boolean {
  const rest = relative(realpathSync(root), realpathSync(path));
  return rest !== '' && rest !== '..' && !rest.startsWith(`..${sep}`) && !isAbsolute(rest);
}

/** The home folder the vitest process started with, as tests/setup-home.ts recorded it. */
function startingHome(): string {
  const home = process.env.AIM_SDK_TESTS_STARTING_HOME;
  if (!home) throw new Error('AIM_SDK_TESTS_STARTING_HOME is not set: tests/setup-home.ts did not run');
  return home;
}

describe('the home folder of a vitest run', () => {
  it("lies under the operating system's temporary folder", () => {
    expect(statSync(homedir()).isDirectory()).toBe(true);
    expect(liesUnder(homedir(), tmpdir()), `the home folder ${homedir()} is outside ${tmpdir()}`).toBe(true);
  });

  it('is set before a test file loads, in HOME and USERPROFILE both', () => {
    expect(HOME_AT_IMPORT).toBe(homedir());
    expect(process.env.HOME).toBe(homedir());
    expect(process.env.USERPROFILE).toBe(homedir());
  });

  it('is not the home the process started with', () => {
    expect(resolve(homedir())).not.toBe(resolve(startingHome()));
    if (existsSync(startingHome())) {
      expect(realpathSync(homedir())).not.toBe(realpathSync(startingHome()));
    }
  });

  it('is the home of a process a test starts', () => {
    const child = spawnSync(process.execPath, ['-p', 'os.homedir()'], { encoding: 'utf-8' });
    expect(child.status, child.stderr).toBe(0);
    expect(child.stdout.trim()).toBe(homedir());
  });

  it('holds no .aim folder until a test writes one, and that one is not in the starting home', () => {
    const aimDir = dirname(sdkCredentialsPath());
    expect(aimDir).toBe(join(homedir(), '.aim'));
    expect(existsSync(aimDir), `${aimDir} was there before this test wrote it`).toBe(false);

    // The test files of a run share its home, so this writes no sign-in and removes what it wrote.
    const name = `written-by-home-folder-per-run-test-${process.pid}.txt`;
    try {
      mkdirSync(aimDir);
      writeFileSync(join(aimDir, name), 'written by a test\n');
      expect(readFileSync(join(homedir(), '.aim', name), 'utf-8')).toBe('written by a test\n');
      expect(existsSync(join(startingHome(), '.aim', name))).toBe(false);
    } finally {
      rmSync(aimDir, { recursive: true, force: true });
    }
  });
});

describe('the vitest configurations', () => {
  it.each([
    { file: 'vitest.config.ts', test: config.test },
    { file: 'vitest.harness.config.ts', test: harnessConfig.test },
  ])('$file names tests/setup-home.ts as a global setup file', ({ test }) => {
    const named = [test?.globalSetup ?? []].flat().map((file) => resolve(SDK_ROOT, file));
    expect(named).toContain(SETUP_FILE);
  });
});
