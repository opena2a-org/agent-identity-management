// What `import { ... } from 'vitest'` gives a test that jest.config.cjs runs:
// jest's globals, and the part of `vi` those tests use, each mapped to the
// jest call that does the same. A test that needs more of `vi` (vi.mock, which
// jest hoists only for its own `jest.mock`) runs under vitest only.
/* global jest, describe, it, test, expect, beforeAll, beforeEach, afterAll, afterEach */

// Every API jest's fake timers can fake; vitest's `toFake` names the ones to
// fake, jest's `doNotFake` the others.
const FAKEABLE = [
  'Date', 'hrtime', 'nextTick', 'performance', 'queueMicrotask',
  'requestAnimationFrame', 'cancelAnimationFrame', 'requestIdleCallback', 'cancelIdleCallback',
  'setImmediate', 'clearImmediate', 'setInterval', 'clearInterval', 'setTimeout', 'clearTimeout',
];

const vi = {
  fn: (...args) => jest.fn(...args),
  spyOn: (...args) => jest.spyOn(...args),
  mocked: (value) => value,
  useFakeTimers(options = {}) {
    const { toFake, ...rest } = options;
    jest.useFakeTimers(toFake ? { ...rest, doNotFake: FAKEABLE.filter((name) => !toFake.includes(name)) } : rest);
    return vi;
  },
  useRealTimers() {
    jest.useRealTimers();
    return vi;
  },
  setSystemTime(time) {
    jest.setSystemTime(time);
    return vi;
  },
  advanceTimersByTime(ms) {
    jest.advanceTimersByTime(ms);
    return vi;
  },
  clearAllTimers() {
    jest.clearAllTimers();
    return vi;
  },
  restoreAllMocks() {
    jest.restoreAllMocks();
    return vi;
  },
};

// vitest's `expect(value, message)`: jest's expect takes the value alone.
const expectWithMessage = Object.assign((value) => expect(value), expect);

module.exports = { describe, it, test, expect: expectWithMessage, beforeAll, beforeEach, afterAll, afterEach, vi };
