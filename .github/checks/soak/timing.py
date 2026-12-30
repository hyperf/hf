"""Bounded flight recorder for the external load process. All *_ns use CLOCK_MONOTONIC except utc_ns."""
from collections import deque
import http.client
from pathlib import Path
import threading
import time

from monitor import PORT, CG, atomic
from workload import MAX_LATE_MS


def counters():
    # Readers may themselves be descheduled. Preserve the read interval.
    snapshot = {"begin_ns": time.monotonic_ns()}
    for field, source in (("cpu", CG/"cpu.stat"), ("schedstat", Path("/proc/thread-self/schedstat")),
                          ("proc", Path("/proc/stat"))):
        try:
            raw = source.read_text()
            if field == "proc":
                snapshot["steal_ticks"] = {p[0]: int(p[8]) for p in map(str.split, raw.splitlines())
                                           if p and p[0].startswith("cpu") and len(p) >= 9}
            else:
                snapshot[field] = raw.strip()
        except OSError as error:
            snapshot[field] = str(error)
    snapshot["end_ns"] = time.monotonic_ns()
    return snapshot


class StopSignal(threading.Event):
    """The first detected fault wins. Cancel other slots before any diagnostic I/O."""
    def __init__(self):
        super().__init__()
        self.recent = deque(maxlen=96)
        # Owned by the scheduler. A 4 s timeout can outlive the recent ring.
        self.outstanding = {}
        self.first = threading.Lock()
        self.failed_slot = None
        self.cause = None

    def fail(self, error, slot=None):
        if not self.first.acquire(blocking=False):
            return
        self.failed_slot = slot
        self.cause = error
        self.set()
        record = dict(mono_ns=time.monotonic_ns(), utc_ns=time.time_ns(),
                      tid=threading.get_native_id(), reason=repr(error))
        if slot:
            record.update(role=slot["role"], key=slot["key"])
        try:
            record["at_stop"] = counters()
            atomic("first-error.json", record)
        except OSError as exc:
            error.add_note(f"first error evidence: {exc}")

    def dump(self):
        # Called only after all timer threads have joined. Include losing timers
        # and cancelled, unsent and indeterminate slots, not just successful HTTP.
        slots = {id(s): s for s in self.recent}
        slots.update((id(s), s) for s in self.outstanding.values())
        if self.failed_slot:
            slots[id(self.failed_slot)] = self.failed_slot
        atomic("last-slots.json", sorted(slots.values(), key=lambda s: s["planned_ns"]))


def check_launch(slot, stage, stopped):
    now = time.monotonic_ns()
    slot[stage] = now
    if stopped.is_set():
        raise RuntimeError("pressure stopped")
    delay = now - slot["planned_ns"]
    if delay > MAX_LATE_MS * 1_000_000:
        raise RuntimeError(f"launch delay {slot['role']} {slot['key']}: {delay/1e6:.6f} ms ({stage})")
    if delay < 0:
        raise RuntimeError("early launch")


class LoadConnection(http.client.HTTPConnection):
    """Exactly one bodyless GET. Recheck the same cap after TCP connect."""
    def __init__(self, slot, stopped):
        super().__init__("127.0.0.1", PORT[slot["role"]], timeout=4)
        self.slot, self.stopped = slot, stopped

    def send(self, data):
        if self.sock is None:
            self.slot["connect_ns"] = time.monotonic_ns()
            self.connect()
            self.slot["connected_ns"] = time.monotonic_ns()
        if self.slot["delivery"] != "unsent":
            raise RuntimeError("unexpected second HTTP write")
        check_launch(self.slot, "write_gate_ns", self.stopped)
        self.slot["delivery"] = "unknown"
        super().send(data)
        self.slot["written_ns"] = time.monotonic_ns()
        self.slot["delivery"] = "written"
        # A deschedule inside the write interval makes a timely launch
        # unprovable. Preserve the write as such and refuse to score it.
        delay = self.slot["written_ns"] - self.slot["planned_ns"]
        if delay > MAX_LATE_MS * 1_000_000:
            raise RuntimeError(f"unverified launch {self.slot['role']} {self.slot['key']}: {delay/1e6:.6f} ms (written_ns)")


def timed_get(slot, stopped, path):
    check_launch(slot, "call_ns", stopped)
    conn = LoadConnection(slot, stopped)
    try:
        conn.request("GET", path)
        response = conn.getresponse()
        slot["headers_ns"] = time.monotonic_ns()
        slot["status"] = response.status
        body = response.read().decode()
        slot["read_ns"] = time.monotonic_ns()
        slot["delivery"] = "reply"
        return response.status, body
    finally:
        conn.close()
