"""
SDK token management for AIM SDK.

This module handles SDK authentication tokens (refresh/access tokens) for the SDK download mode.
Note: This is NOT OAuth provider authentication (Google/Microsoft/Okta) - that was removed.
This manages the JWT tokens embedded in downloaded SDKs for zero-config authentication.

Handles automatic token refresh with token rotation. The tokens are kept by the
key store (``aim_sdk.keystore``), which says which backend it uses.

Security Note:
- JWT tokens are parsed using PyJWT library for proper structure validation
- Signature verification is NOT performed locally (server uses HS256 with secret key)
- Full token validation occurs server-side when tokens are used for API calls
- Local parsing is only for reading claims (expiry, token ID) for housekeeping
"""

import hashlib
import json
import os
import sys
import time
from pathlib import Path
from typing import Optional, Dict, Any

import jwt  # PyJWT for proper JWT parsing
import requests

from .exceptions import AuthenticationError
from .credentials import (
    load_sdk_credentials as _load_sdk_credentials_from_module,
    save_sdk_credentials as _save_sdk_credentials_to_module,
    get_sdk_credentials_path,
    print_sdk_credentials_not_found_error,
    print_token_expired_error,
    read_sdk_credentials_file,
    sdk_credentials_lock,
    STORED_ADDRESS_HAS_USER_INFO,
    has_user_info,
)
from .keystore import get_key_store
from .security_logging import security_logger, AuthnEventType, CredEventType


class _StoredAddressHasUserInfo(Exception):
    """The stored server address has a user name or password; nothing is sent to it."""

# Try to import secure storage (optional dependency)
try:
    from .secure_storage import SecureCredentialStorage
    SECURE_STORAGE_AVAILABLE = True
    SECURE_STORAGE_WARNING = None
except ImportError as e:
    SECURE_STORAGE_AVAILABLE = False
    SECURE_STORAGE_WARNING = (
        "SECURITY WARNING: Secure storage packages not installed.\n"
        "   Credentials will be stored in PLAINTEXT without encryption.\n"
        "   For encrypted storage, install: pip install cryptography keyring\n"
    )


# Expected JWT issuers from AIM server
VALID_JWT_ISSUERS = {"agent-identity-management", "agent-identity-management-sdk"}

# Key in the SDK credentials file that holds the access token issued with the
# stored refresh token, so another process sharing the file uses that pair
# instead of refreshing again. Not `accessToken`: that key marks a credential
# written by `aim-sdk login` (credentials.detect_credential_origin).
SHARED_ACCESS_TOKEN_KEY = "sharedAccessToken"


def _stored_refresh_token(credentials: Optional[Dict[str, Any]]) -> Optional[str]:
    if not credentials:
        return None
    return credentials.get('refreshToken') or credentials.get('refresh_token')


def _token_fingerprint(token: str) -> str:
    return hashlib.sha256(token.encode("utf-8")).hexdigest()


def decode_jwt_claims(token: str) -> Optional[Dict[str, Any]]:
    """
    Decode JWT token claims using PyJWT library.

    Security Note:
    - Signature verification is NOT performed (server uses HS256 with secret key)
    - Full token validation occurs server-side when tokens are used for API calls
    - This function only reads claims for housekeeping (expiry, token ID)
    - Basic structure validation is performed by PyJWT

    Args:
        token: JWT token string

    Returns:
        Dictionary of claims or None if token is malformed
    """
    try:
        # Decode without signature verification (we don't have the secret)
        # PyJWT still validates JWT structure (3 parts, valid base64, valid JSON)
        claims = jwt.decode(
            token,
            options={
                "verify_signature": False,  # Server uses HS256, we don't have secret
                "verify_exp": False,  # We check expiry manually
                "verify_aud": False,
                "verify_iss": False,  # We check issuer separately for logging
            }
        )

        # Basic sanity check: verify issuer looks like it came from AIM
        issuer = claims.get("iss", "")
        if issuer and issuer not in VALID_JWT_ISSUERS:
            # Log but don't fail - could be a new issuer we don't know about
            import warnings
            warnings.warn(
                f"JWT has unexpected issuer '{issuer}'. Expected one of: {VALID_JWT_ISSUERS}",
                UserWarning,
                stacklevel=2
            )

        return claims

    except jwt.exceptions.DecodeError as e:
        # Token is malformed (not a valid JWT)
        print(f"Warning: Failed to decode JWT: {e}")
        return None
    except Exception as e:
        print(f"Warning: Unexpected error decoding JWT: {e}")
        return None


class OAuthTokenManager:
    """
    Manages OAuth tokens with automatic refresh and token rotation.

    Security features:
    - Automatic token refresh when expired
    - Token rotation: new refresh token on each refresh
    - Secure encrypted storage (if cryptography + keyring installed)
    - Automatic credential updates when tokens rotate
    """

    def __init__(
        self,
        credentials_path: Optional[str] = None,
        use_secure_storage: bool = True,
        allow_plaintext_fallback: bool = True,
    ):
        """
        Initialize OAuth token manager with intelligent credential discovery.

        Args:
            credentials_path: Path to credentials.json file (default: auto-discover via credentials module)
            use_secure_storage: Use encrypted storage if available (default: True)
            allow_plaintext_fallback: If True (default), fall back to plaintext with warning when
                                     secure storage is unavailable. If False, raise an error instead.
        """
        # Use the centralized credentials module for path discovery
        if credentials_path:
            self.credentials_path = Path(credentials_path)
        else:
            self.credentials_path = get_sdk_credentials_path()

        self.credentials: Optional[Dict[str, Any]] = None
        self.access_token: Optional[str] = None
        self.access_token_expiry: Optional[float] = None
        # The refresh token the server last refused in this process. A refused
        # token stays refused, so it is not presented again.
        self._refused_refresh_token: Optional[str] = None
        # Why the last ``revoke_token`` left the stored credentials in place,
        # or None when it removed them.
        self.local_credentials_not_removed: Optional[str] = None

        # Audit #12: the encrypted shadow file (~/.aim/sdk_credentials.encrypted)
        # used to be written alongside the JSON file by SecureCredentialStorage.
        # Every other code path read the JSON only, so the encrypted file was a
        # write-only secondary store that could drift from the JSON and that
        # operators had to delete manually to recover from corruption. The JSON
        # at SDK_CREDENTIALS_FILE (mode 0600) is now the single source of truth.
        # `use_secure_storage` and `allow_plaintext_fallback` are kept for ABI
        # stability and ignored; the storage layer is JSON in all configurations.
        self.use_secure_storage = False
        self.secure_storage = None

        # One-time migration: if the deprecated encrypted shadow file exists,
        # decrypt it into the JSON store and delete the orphan. Subsequent
        # runs find no encrypted file and skip the migration.
        self._migrate_encrypted_shadow_if_present()

        # Load credentials if they exist
        if self._credentials_exist():
            self.load_credentials()

    def _migrate_encrypted_shadow_if_present(self) -> None:
        """Migrate the deprecated encrypted shadow file (audit #12) to JSON.

        Strategy:
          - If no encrypted file exists, no-op.
          - If the secure-storage libs are present, attempt to decrypt and
            save the contents into the JSON store via the centralized module.
          - If decryption fails (missing keyring entry, corrupted file), the
            JSON file is authoritative — log and delete the orphan.
          - Always delete the encrypted file at the end so subsequent runs
            skip this branch entirely.
        """
        store = get_key_store()
        encrypted_path = store.sdk_token_shadow_location(self.credentials_path)
        if not store.has_sdk_token_shadow(encrypted_path):
            return

        migrated = False
        decrypt_failed = False
        if SECURE_STORAGE_AVAILABLE:
            try:
                legacy_storage = SecureCredentialStorage(str(self.credentials_path))
                creds = legacy_storage.load_credentials()
                if creds:
                    # Persist BEFORE deleting the encrypted file. If the JSON
                    # write fails, the encrypted file is left in place so the
                    # next run can retry — we never delete the only copy of
                    # credentials we still need.
                    _save_sdk_credentials_to_module(creds)
                    print(
                        f"Migrated credentials from encrypted shadow file to JSON "
                        f"single source of truth at {self.credentials_path}."
                    )
                    migrated = True
            except Exception as e:
                decrypt_failed = True
                print(
                    f"Warning: Could not migrate legacy encrypted credentials at "
                    f"{encrypted_path} ({e}); leaving the file in place."
                )

        # Only remove the encrypted file when we either migrated successfully
        # or we know we cannot decrypt it at all (SECURE_STORAGE_AVAILABLE is
        # False — the keyring + cryptography libs are gone). If decryption was
        # attempted and failed (decrypt_failed=True), preserve the file so the
        # operator can recover manually.
        should_remove = migrated or (not SECURE_STORAGE_AVAILABLE and not decrypt_failed)
        if should_remove:
            try:
                store.delete_sdk_token_shadow(encrypted_path)
                if not migrated:
                    print(
                        f"Removed deprecated encrypted credentials file at "
                        f"{encrypted_path} (single-source-of-truth migration, audit #12)."
                    )
            except Exception:
                pass

    def _credentials_exist(self) -> bool:
        """Check if credentials exist on disk (JSON single source of truth)."""
        return get_key_store().has_sdk_token(self.credentials_path)

    def load_credentials(self) -> bool:
        """
        Load SDK credentials with proper type validation.

        Uses the centralized credentials module which:
        - Checks the correct SDK credentials path
        - Migrates from legacy locations if needed
        - Validates credential type (SDK vs Agent)

        Returns:
            True if SDK credentials were loaded successfully
        """
        try:
            creds = _load_sdk_credentials_from_module()
            if creds:
                self.credentials = creds
                return True
            return False
        except Exception as e:
            print(f"Warning: Failed to load credentials: {e}")
            return False

    def save_credentials(self, credentials: Dict[str, Any]) -> bool:
        """
        Save SDK credentials securely.

        Uses the centralized credentials module to ensure proper
        file location and schema versioning.

        Args:
            credentials: SDK credentials dictionary to save

        Returns:
            True if saved successfully
        """
        try:
            _save_sdk_credentials_to_module(credentials)
            self.credentials = credentials
            return True
        except Exception as e:
            print(f"Warning: Failed to save credentials: {e}")
            return False

    def has_credentials(self) -> bool:
        """Check if credentials are available."""
        return self.credentials is not None

    def get_access_token(self, suppress_errors: bool = False) -> Optional[str]:
        """
        Get a valid access token, refreshing if necessary.

        Args:
            suppress_errors: If True, suppress error messages when refresh fails.
                           Use this when you have a fallback authentication mechanism.

        Returns:
            Valid access token or None if not available
        """
        if not self.credentials:
            return None

        # Check if current token is still valid (with 60s buffer)
        if self.access_token and self.access_token_expiry:
            if time.time() < (self.access_token_expiry - 60):
                return self.access_token

        # Need to refresh token
        return self._refresh_token(suppress_errors=suppress_errors)

    def _refresh_token(self, suppress_errors: bool = False) -> Optional[str]:
        """
        Refresh access token using refresh token.

        Implements token rotation:
        - Server returns new access_token AND new refresh_token
        - Old refresh token is invalidated
        - New refresh token is saved to credentials

        Several processes can share the credentials file, and each refresh
        token is accepted once. The refresh runs under a cross-process lock on
        the file and starts by re-reading it: a pair another process already
        obtained is used as is, and a refresh token another process rotated is
        never presented.

        Args:
            suppress_errors: If True, suppress error messages when refresh fails.
                           Use this when you have a fallback authentication mechanism.

        Returns:
            New access token or None if refresh failed
        """
        try:
            with sdk_credentials_lock():
                self._adopt_stored_credentials()
                shared = self._use_shared_access_token()
                if shared:
                    return shared
                refresh_token = _stored_refresh_token(self.credentials)
                if refresh_token and refresh_token == getattr(self, '_refused_refresh_token', None):
                    # The server refused this token already and would refuse it again.
                    return None
                return self._refresh_token_locked(suppress_errors=suppress_errors)
        except OSError as e:
            # Includes SDKCredentialsLockTimeout. Refreshing without the lock
            # could present a token another process is rotating, which ends
            # the sign-in for every process, so this refresh is skipped.
            security_logger.log_authentication(
                AuthnEventType.TOKEN_REFRESH_FAILED,
                success=False,
                error=f"Credentials lock not acquired: {e}"
            )
            if not suppress_errors:
                print(f"Warning: Token refresh skipped, the credentials lock was not acquired: {e}")
            return None

    def _adopt_stored_credentials(self) -> None:
        """Replace the in-memory credentials with the file as it is now.

        Called under the credentials lock, so no other process using the lock
        changes the file until this refresh is saved.
        """
        stored = read_sdk_credentials_file()
        if stored is None:
            return
        if _stored_refresh_token(stored) != _stored_refresh_token(self.credentials):
            self.access_token = None
            self.access_token_expiry = None
        self.credentials = stored

    def _use_shared_access_token(self) -> Optional[str]:
        """Use the access token stored with the current refresh token, if still valid."""
        shared = (self.credentials or {}).get(SHARED_ACCESS_TOKEN_KEY)
        refresh_token = _stored_refresh_token(self.credentials)
        if not isinstance(shared, dict) or not refresh_token:
            return None
        token = shared.get('token')
        if not token or shared.get('refreshTokenSha256') != _token_fingerprint(refresh_token):
            return None
        payload = decode_jwt_claims(token)
        expiry = payload.get('exp') if payload else None
        if not isinstance(expiry, (int, float)) or time.time() >= expiry - 60:
            return None
        self.access_token = token
        self.access_token_expiry = expiry
        return token

    def _share_access_token(self) -> None:
        """Store the current access token with the refresh token it was issued with."""
        credentials = self.credentials
        if credentials is None:
            return
        refresh_token = _stored_refresh_token(credentials)
        if self.access_token and refresh_token:
            credentials[SHARED_ACCESS_TOKEN_KEY] = {
                "token": self.access_token,
                "refreshTokenSha256": _token_fingerprint(refresh_token),
            }
        else:
            credentials.pop(SHARED_ACCESS_TOKEN_KEY, None)

    def _refresh_token_locked(self, suppress_errors: bool = False) -> Optional[str]:
        """Present the stored refresh token. The caller holds the credentials lock."""
        # Support both camelCase and snake_case for backward compatibility
        has_refresh_token = 'refreshToken' in self.credentials or 'refresh_token' in self.credentials
        if not self.credentials or not has_refresh_token:
            security_logger.log_authentication(
                AuthnEventType.TOKEN_REFRESH_FAILED,
                success=False,
                error="No refresh token available"
            )
            return None

        aim_url = self.credentials.get('aimUrl') or self.credentials.get('aim_url', 'http://localhost:8080')
        refresh_token = self.credentials.get('refreshToken') or self.credentials.get('refresh_token')
        token_id = self.credentials.get('sdkTokenId', '')[:8] + "..." if self.credentials.get('sdkTokenId') else None

        if has_user_info(aim_url):
            # `requests` would send the user name and password as an
            # Authorization: Basic header; no request is made (#859).
            security_logger.log_authentication(
                AuthnEventType.TOKEN_REFRESH_FAILED,
                success=False,
                error="Stored server address has a user name or password",
                details={"token_id": token_id}
            )
            if not suppress_errors:
                print(STORED_ADDRESS_HAS_USER_INFO)
            return None

        try:
            # Call token refresh endpoint (with rotation support)
            refresh_url = f"{aim_url.rstrip('/')}/api/v1/auth/refresh"

            response = requests.post(
                refresh_url,
                json={"refreshToken": refresh_token},
                timeout=10
            )

            if response.status_code != 200:
                error_data = response.json() if response.headers.get('content-type', '').startswith('application/json') else {}
                error_msg = error_data.get('error', response.text)

                # A refused token is not presented anywhere else. The recovery
                # route (POST /api/v1/auth/sdk/recover) mints only for a
                # sign-in's access token, which the SDK does not hold, so the
                # banner names how to replace the credential. It is shown only
                # when suppress_errors is False (no fallback auth available).
                if 'revoked' in error_msg.lower() or 'invalid' in error_msg.lower():
                    security_logger.log_authentication(
                        AuthnEventType.TOKEN_EXPIRED,
                        success=False,
                        error="Refresh token refused",
                        details={"token_id": token_id}
                    )
                    if not suppress_errors:
                        print_token_expired_error(aim_url, self.credentials)
                else:
                    security_logger.log_authentication(
                        AuthnEventType.TOKEN_REFRESH_FAILED,
                        success=False,
                        error=error_msg,
                        details={"token_id": token_id, "http_status": response.status_code}
                    )
                    if not suppress_errors:
                        print(f"Warning: Token refresh failed with status {response.status_code}: {error_msg}")

                if response.status_code == 401:
                    self._refused_refresh_token = refresh_token
                return None

            data = response.json()
            self.access_token = data.get('accessToken')

            # Check if server returned new refresh token (token rotation)
            new_refresh_token = data.get('refreshToken')
            rotated = bool(new_refresh_token and new_refresh_token != refresh_token)
            new_token_id_full = None
            if rotated:
                # Token rotation: save new refresh token
                self.credentials['refreshToken'] = new_refresh_token

                # Also update sdkTokenId if present in the new token (using PyJWT)
                token_payload = decode_jwt_claims(new_refresh_token)
                if token_payload:
                    new_token_id_full = token_payload.get('jti')
                    if new_token_id_full:
                        self.credentials['sdkTokenId'] = new_token_id_full

            # Saved on every refresh, rotated or not, so another process
            # sharing the file uses this pair instead of refreshing again.
            self._share_access_token()
            self.save_credentials(self.credentials)

            if rotated:
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_ROTATED,
                    credential_type="sdk_oauth",
                    success=True,
                    details={
                        "old_token_id": token_id,
                        "new_token_id": new_token_id_full[:8] + "..." if new_token_id_full else None
                    }
                )
                # Audit #12: explicit that the prior refresh token is now revoked
                # server-side so the user understands why an out-of-band copy
                # (other machine, another venv, bundled SDK) would stop working.
                print(
                    "Token rotated successfully. Old refresh token revoked "
                    f"(new id: {new_token_id_full[:8] + '...' if new_token_id_full else 'unknown'})"
                )

            # Decode token to get expiry using PyJWT
            if self.access_token:
                payload = decode_jwt_claims(self.access_token)
                if payload:
                    self.access_token_expiry = payload.get('exp')
                else:
                    # Assume 1 hour expiry if we can't decode
                    self.access_token_expiry = time.time() + 3600

            security_logger.log_authentication(
                AuthnEventType.TOKEN_REFRESH,
                success=True,
                details={"token_id": token_id}
            )
            return self.access_token

        except Exception as e:
            # token_id is defined earlier in the function, so it should always be available
            # Use getattr on locals() as a safer alternative to dir() check
            local_token_id = locals().get('token_id')
            security_logger.log_authentication(
                AuthnEventType.TOKEN_REFRESH_FAILED,
                success=False,
                error=str(e),
                details={"token_id": local_token_id}
            )
            if not suppress_errors:
                # A requests failure is printed as every other one the SDK
                # reports (host, failure class, next step): its own text is
                # urllib3's connection-pool chain.
                from .client import _render_error

                print(f"Warning: Token refresh failed: {_render_error(e, aim_url)}")
            return None

    def get_auth_header(self) -> Dict[str, str]:
        """
        Get authorization header with current access token.

        Returns:
            Dictionary with Authorization header or empty dict
        """
        token = self.get_access_token()
        if token:
            return {"Authorization": f"Bearer {token}"}
        return {}

    def revoke_token(self) -> bool:
        """
        Revoke the stored pair through the server's logout route and delete
        the local credentials.

        Posts ``POST {aim_url}/api/v1/auth/logout`` once, with the stored
        access token as the bearer (when the file holds one) and the refresh
        token in the JSON body. The server answers ``revoked.refreshToken``
        true only when it wrote the token's id to its denylist; anything else
        (a refusal, an unreachable server, an older backend or one without
        revocation configured) is reported as unconfirmed, with the refresh
        token's expiry, because the token then stays usable until it expires.
        The local credentials are deleted on every path. A delete the key
        store does not carry out is not passed over: the refresh token is then
        still stored on this machine, which is said on stderr and kept in
        ``local_credentials_not_removed`` as the reason (None once they are
        removed), and nothing printed says they were deleted. Never raises.

        Returns:
            True only when the server confirmed the refresh token's revocation.
        """
        self.local_credentials_not_removed = None
        has_refresh_token = 'refreshToken' in self.credentials or 'refresh_token' in self.credentials if self.credentials else False
        if not self.credentials or not has_refresh_token:
            return False

        aim_url = self.credentials.get('aimUrl') or self.credentials.get('aim_url', 'http://localhost:8080')
        refresh_token = self.credentials.get('refreshToken') or self.credentials.get('refresh_token')
        access_token = self.credentials.get('accessToken') or self.credentials.get('access_token')

        headers = {"Content-Type": "application/json"}
        if access_token:
            headers["Authorization"] = f"Bearer {access_token}"

        confirmed = False
        reason = None
        try:
            if has_user_info(aim_url):
                # No request is made to this address (#859).
                raise _StoredAddressHasUserInfo()
            response = requests.post(
                f"{aim_url.rstrip('/')}/api/v1/auth/logout",
                json={"refreshToken": refresh_token},
                headers=headers,
                timeout=10,
            )
            try:
                body = response.json() if response.content else {}
            except ValueError:
                body = {}
            if not isinstance(body, dict):
                body = {}
            if response.status_code == 200:
                report = body.get('revoked')
                if isinstance(report, dict) and report.get('refreshToken') is True:
                    confirmed = True
                elif report is None:
                    reason = ("the server answered 200 without a revocation report: the backend is "
                              "older than this SDK, or revocation is disabled on the server (no Redis; "
                              "its startup log says 'Token revocation disabled')")
                else:
                    reason = "the server did not confirm the refresh token's revocation"
            else:
                detail = body.get('error') or body.get('message') or ''
                reason = f"the server answered HTTP {response.status_code}" + (f" ({detail})" if detail else "")
        except _StoredAddressHasUserInfo:
            reason = ("the server address stored with the sign-in has a user name or password, "
                      "so no request was sent")
        except requests.RequestException as e:
            reason = f"the server was unreachable ({type(e).__name__})"
        except Exception as e:  # noqa: BLE001 - logout must never raise
            reason = f"the request failed ({type(e).__name__})"

        # Delete local credentials regardless of the server's answer.
        try:
            get_key_store().delete_sdk_token(self.credentials_path)
        except Exception as e:  # noqa: BLE001 - logout must never raise
            self.local_credentials_not_removed = " ".join(str(e).split()) or type(e).__name__
        not_removed = self.local_credentials_not_removed
        self.credentials = None
        self.access_token = None
        self.access_token_expiry = None

        if not confirmed:
            expiry = "until it expires (JWT_REFRESH_TTL, 7 days by default)"
            claims = decode_jwt_claims(refresh_token) if refresh_token else None
            exp = claims.get('exp') if isinstance(claims, dict) else None
            if isinstance(exp, (int, float)):
                expiry = "until " + time.strftime("%Y-%m-%d %H:%M UTC", time.gmtime(exp))
            if not_removed is None:
                print(f"Revocation not confirmed: {reason}. The refresh token stays usable {expiry}; "
                      f"the local credentials were deleted.")
            else:
                print(f"Revocation not confirmed: {reason}. The refresh token stays usable {expiry}.")
        if not_removed is not None:
            print(f"The local credentials were not removed ({not_removed}): the refresh token is "
                  f"still stored on this machine, at {self.credentials_path}.", file=sys.stderr)
        return confirmed

def load_sdk_credentials(use_secure_storage: bool = True) -> Optional[Dict[str, Any]]:
    """Load SDK credentials from the JSON single source of truth.

    Audit #12: the encrypted shadow file was removed as a credential store;
    OAuthTokenManager performs a one-time migration from any leftover
    `.encrypted` file. The `use_secure_storage` parameter is preserved for
    ABI stability but ignored.

    Returns SDK OAuth credentials (refreshToken, sdkTokenId) or None.
    For agent credentials, use load_agent_credentials() from the
    credentials module.
    """
    return _load_sdk_credentials_from_module()
