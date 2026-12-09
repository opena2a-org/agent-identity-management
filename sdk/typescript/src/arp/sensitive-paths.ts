import * as path from 'path';

/**
 * Paths an agent should never touch, matched anywhere in the path. `.env` is
 * not here: it is matched by file name only (`isEnvFileName`), because a
 * substring test also caught `.envrc`, `.environment/` and `.env.example`.
 */
const SENSITIVE_PATH_PARTS = [
  '.ssh', '.aws', '.gnupg', '.kube', '.config/gcloud',
  '.docker/config.json', '.npmrc', '.pypirc',
  '.git-credentials', 'wallet.json',
  '.bashrc', '.zshrc', '.bash_profile', '.profile',
  '.gitconfig', '.netrc', '.pgpass',
];

/** `.env`, or `.env.<suffix>` such as `.env.local` or `.env.production`. */
const ENV_FILE_NAME = /^\.env(?:\.[^/\\]+)?$/;

/** Suffixes of a committed placeholder file, which holds no secret. */
const ENV_TEMPLATE_SUFFIX = /\.(?:example|sample|template)$/;

/**
 * True when `name` (a file name, not a path) is a dotenv file: `.env` or
 * `.env.<suffix>`, except one ending in `.example`, `.sample` or `.template`.
 */
export function isEnvFileName(name: string): boolean {
  return ENV_FILE_NAME.test(name) && !ENV_TEMPLATE_SUFFIX.test(name);
}

/**
 * True when `filePath` contains a sensitive path part, or its last segment is
 * a dotenv file name (`isEnvFileName`).
 */
export function isSensitivePath(filePath: string): boolean {
  if (isEnvFileName(path.basename(filePath))) return true;
  return SENSITIVE_PATH_PARTS.some((part) => filePath.includes(part));
}
