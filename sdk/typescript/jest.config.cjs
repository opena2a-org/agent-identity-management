// The ARP engine's tests run under jest as well as vitest, for a reader who
// runs `npx jest tests/arp`: `npm test` (vitest) runs every test, this runs
// the engine's. Their TypeScript is compiled by scripts/jest/transform-ts.cjs
// with the package's own `typescript`, and their `vitest` import is
// scripts/jest/vitest.cjs. Jest is not a dependency of the package.
module.exports = {
  rootDir: __dirname,
  testEnvironment: 'node',
  testMatch: ['<rootDir>/tests/arp/engine/**/*.test.ts'],
  transform: { '\\.(ts|js|mjs)$': '<rootDir>/scripts/jest/transform-ts.cjs' },
  // These dependencies ship only ES modules; they are compiled to CommonJS too.
  transformIgnorePatterns: ['/node_modules/(?!(@noble|@opena2a)/)'],
  moduleNameMapper: {
    '^vitest$': '<rootDir>/scripts/jest/vitest.cjs',
    // Sources import each other as `./name.js`, which is `./name.ts` here.
    '^(\\.{1,2}/.*)\\.js$': '$1',
  },
};
