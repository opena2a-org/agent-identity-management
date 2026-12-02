// Jest transform for the TypeScript test and source files that jest.config.cjs
// runs. It compiles each file on its own with the package's own `typescript`,
// to CommonJS, without type checking (`npm run typecheck` does that).
// `import.meta.url`, which CommonJS has not, becomes this file's URL, as
// tsup's `shims` makes it in the package's CJS build.
const crypto = require('crypto');
const fs = require('fs');
const ts = require('typescript');

// Jest's cache of compiled files is kept for as long as this file and the
// compiler are unchanged.
const SELF = fs.readFileSync(__filename, 'utf8') + ts.version;

module.exports = {
  getCacheKey(sourceText, sourcePath) {
    return crypto.createHash('sha256').update(SELF).update('\0').update(sourcePath).update('\0').update(sourceText).digest('hex');
  },
  process(sourceText, sourcePath) {
    const { outputText, sourceMapText } = ts.transpileModule(sourceText, {
      fileName: sourcePath,
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2022,
        esModuleInterop: true,
        sourceMap: true,
        inlineSources: true,
      },
    });
    const code = outputText.replace(/\bimport\.meta\.url\b/g, "require('url').pathToFileURL(__filename).href");
    return { code, map: sourceMapText };
  },
};
