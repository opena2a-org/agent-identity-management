"""
Loads the SDK's instrumentation into a program `aim-sdk run` starts.

Python imports a module named ``sitecustomize`` before it runs a program, from
the first folder of its path that has one. `aim-sdk run` puts this folder first
on the PYTHONPATH of the one process it starts, so no file of the user and no
other Python program is touched. This file first undoes that: the folder leaves
the path and PYTHONPATH, so the programs this one starts are not affected, and
the sitecustomize this one stands in front of, if there is one, is imported.

A launcher that is not Python, a shell for one, hands the same environment to
every program it starts. The first Python process reads what `aim-sdk run`
handed over; each one after it finds nothing to read, or no such descriptor, or
another open file under the number, and only steps aside.

A second descriptor comes with the first. While a process has it open,
`aim-sdk run` knows that what it handed over can still be read, and leaves it
alone. Nothing is written to it but one byte by a process that read what was
handed over and could not load the instrumentation. It is closed here once this process has read or
stepped aside, so the program starts with neither.
"""

import os
import stat
import sys


def _step_aside():
    """Undo the PYTHONPATH `aim-sdk run` set, and return what it says of the two descriptors it handed over."""
    here = os.path.dirname(__file__)
    sys.path[:] = [entry for entry in sys.path if entry != here]
    first, _, rest = os.environ.get("PYTHONPATH", "").partition(os.pathsep)
    if first == here:
        if rest:
            os.environ["PYTHONPATH"] = rest
        else:
            del os.environ["PYTHONPATH"]
    return os.environ.pop("AIM_SDK_RUN_FD", None)


def _import_the_one_behind():
    this = sys.modules.pop("sitecustomize", None)
    try:
        import sitecustomize  # noqa: F401
    except ImportError as e:
        if this is not None:
            sys.modules["sitecustomize"] = this
        if e.name != "sitecustomize":
            raise


def _handed_over(stated):
    """
    A descriptor `aim-sdk run` handed over, or None when this process does not
    have it. `stated` is its number and the device and inode of the pipe: the
    number alone can be closed here, or name a file the launcher opened.
    """
    try:
        number, device, inode = (int(part) for part in stated.split(":"))
        found = os.fstat(number)
    except (ValueError, OSError):
        return None
    ours = stat.S_ISFIFO(found.st_mode) and (found.st_dev, found.st_ino) == (device, inode)
    return number if ours else None


def _load(descriptor, holding):
    """
    Load the instrumentation, or leave the program as it is: no failure here
    reaches the program or its output. Python would write "Error in
    sitecustomize" to standard error for an exception that left this file.
    """
    import warnings

    # No thread but this one runs yet, and the filters are put back before the
    # program's first line. A program started with warnings as errors loads
    # the instrumentation all the same, and a warning of the SDK's imports is
    # not written into its output.
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        try:
            from aim_sdk.run_command import attach
        except Exception:
            # This Python has no SDK, or an older one. What was handed over stays
            # unread, and `aim-sdk run` says that nothing was loaded.
            os.close(descriptor)
            return
        try:
            attach(descriptor)
        except Exception:
            # What was handed over is read, so `aim-sdk run` is told here that
            # nothing was loaded: one byte on the descriptor it watches.
            try:
                if holding is not None:
                    os.write(holding, b"!")
            except OSError:
                pass


_unread, _, _holding = (_step_aside() or "").partition(",")
_descriptor, _holding = _handed_over(_unread), _handed_over(_holding)
try:
    _import_the_one_behind()
finally:
    try:
        if _descriptor is not None:
            _load(_descriptor, _holding)
    finally:
        # Last: until here `aim-sdk run` must see that this process can still read.
        if _holding is not None:
            os.close(_holding)
