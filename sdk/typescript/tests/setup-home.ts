/**
 * Gives every vitest run of this SDK a home folder of its own.
 *
 * The SDK reads the stored sign-in under ~/.aim and keeps its runtime files
 * under ~/.opena2a, so a test that reaches the real home folder can pass or
 * fail on a developer's own sign-in, or on what a run beside it left there.
 *
 * The vitest configurations name this file as `globalSetup`, not in
 * `setupFiles`. A test worker is a thread: assigning process.env.HOME there
 * changes the thread's copy of the environment, not the one os.homedir()
 * reads. vitest runs this file once, in its main process, before it starts a
 * worker, so os.homedir() in every test, and in every process a test starts
 * with the inherited environment, is the temporary folder.
 *
 * tests/home-folder-per-run.test.ts holds this.
 */

import { mkdtempSync, rmSync } from 'fs';
import { homedir, tmpdir } from 'os';
import { join } from 'path';

export default function setupHome(): () => void {
  // The home the process started with, for the test to compare against.
  process.env.AIM_SDK_TESTS_STARTING_HOME = homedir();

  const home = mkdtempSync(join(tmpdir(), 'aim-typescript-sdk-tests-home-'));
  process.env.HOME = home;
  process.env.USERPROFILE = home;

  return () => rmSync(home, { recursive: true, force: true, maxRetries: 3 });
}
