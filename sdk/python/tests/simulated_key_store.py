"""
A stand-in for the operating system's key store, for the tests.

It answers the three calls the SDK makes to a ``keyring`` backend and keeps its
entries in one JSON file, outside every home directory of a test, so that a
child process and a second home meet the same key store, as they do on one
machine. It names itself as ``keyring``'s Secret Service backend, which is how
the SDK recognises a system key store.
"""
import json
import os
from pathlib import Path


class SimulatedRing:
    def __init__(self, path, entry_bytes=None):
        self.path = Path(path)
        self.entry_bytes = entry_bytes  # the most one entry holds, as UTF-16, as on Windows

    def entries(self):
        return json.loads(self.path.read_text()) if self.path.exists() else {}

    def _save(self, entries):
        self.path.write_text(json.dumps(entries))

    def get_password(self, service, username):
        return self.entries().get(f"{service}|{username}")

    def set_password(self, service, username, password):
        if self.entry_bytes and len(password.encode("utf-16-le")) > self.entry_bytes:
            raise OSError("the entry is too long")
        # As keyring does on macOS: the old entry is deleted, then the new one is added.
        entries = self.entries()
        if entries.pop(f"{service}|{username}", None) is not None:
            self._save(entries)
        entries[f"{service}|{username}"] = password
        self._save(entries)

    def delete_password(self, service, username):
        entries = self.entries()
        if f"{service}|{username}" not in entries:
            raise KeyError("no such entry")
        del entries[f"{service}|{username}"]
        self._save(entries)


SimulatedRing.__module__ = "keyring.backends.SecretService"


def start_and_be_killed(ring_path, step, remove_first=False):
    """Start the SDK on the home directory of this process and end the process,
    with no clean-up, just before the ``step``-th change to a file or an entry.

    ``remove_first`` plants the fault the move must not have: the file is
    removed before the key store has the record.
    """
    import keyring

    from aim_sdk import keystore

    ring = SimulatedRing(ring_path)
    done = [0]

    def killed_before(real):
        def call(*args, **kwargs):
            done[0] += 1
            if done[0] == step:
                os._exit(9)
            return real(*args, **kwargs)
        return call

    ring._save = killed_before(ring._save)
    ring.get_password = killed_before(ring.get_password)
    keystore._write_private_json = killed_before(keystore._write_private_json)
    Path.unlink = killed_before(Path.unlink)
    keyring.get_keyring = lambda: ring
    if remove_first:
        write = keystore.SystemKeyStore._write

        def remove_then_write(self, record, value):
            self._file(record).unlink()
            write(self, record, value)

        keystore.SystemKeyStore._write = remove_then_write
    keystore.get_key_store()
