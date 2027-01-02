// The number of characters a new password needs. The server refuses a shorter
// one when a password is set or changed (MinPasswordLength in
// apps/backend/internal/infrastructure/auth/password.go); the forms say so
// before they send it. A sign-in asks nothing of the length.
export const MIN_PASSWORD_LENGTH = 12;

// Characters are counted as the server counts them: a character outside the
// basic plane is two UTF-16 units and one character.
export function hasMinimumPasswordLength(password: string): boolean {
  return Array.from(password).length >= MIN_PASSWORD_LENGTH;
}
