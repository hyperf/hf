"""Isolated timer and transport controls. No database, service or external endpoint."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import chdir
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import tempfile
import threading
import time
import unittest
from unittest.mock import Mock, patch

import monitor
import run
import timing
import verify


def example():
    return dict(role="control", key=738, planned_ns=1_000_000_000, delivery="unsent")


class TimingTests(unittest.TestCase):
    def test_before_http(self):
        for late in (100_000_001, 101_506_000):
            slot = example()
            with patch.object(timing.time, "monotonic_ns", return_value=slot["planned_ns"]+late), \
                    patch.object(timing, "LoadConnection") as connection:
                with self.assertRaisesRegex(RuntimeError, "launch delay control 738"):
                    timing.timed_get(slot, timing.StopSignal(), "/")
                connection.assert_not_called()
            self.assertEqual(slot["delivery"], "unsent")

    def test_recheck_after_connect(self):
        slot = example()
        conn = timing.LoadConnection(slot, timing.StopSignal())
        wire = Mock()
        with patch.object(conn, "connect", side_effect=lambda: setattr(conn, "sock", wire)), \
                patch.object(timing.time, "monotonic_ns", side_effect=[1_000_001_000, 1_100_000_000, 1_100_000_001]):
            with self.assertRaisesRegex(RuntimeError, "write_gate_ns"):
                conn.send(b"request")
        wire.sendall.assert_not_called()
        self.assertEqual(slot["delivery"], "unsent")

    def test_write_failure_not_classified_as_unsent(self):
        slot = example()
        conn = timing.LoadConnection(slot, timing.StopSignal())
        conn.sock = Mock()
        conn.sock.sendall.side_effect = BrokenPipeError()
        with patch.object(timing.time, "monotonic_ns", return_value=1_100_000_000):
            with self.assertRaises(BrokenPipeError):
                conn.send(b"request")
        self.assertEqual(slot["delivery"], "unknown")

    def test_replay_late_slot_preserves_first_failure(self):
        with tempfile.TemporaryDirectory() as directory, chdir(directory):
            cancelled = timing.StopSignal()
            with self.assertRaisesRegex(RuntimeError, "launch delay"):
                with run.save_inflight(set(), cancelled), ThreadPoolExecutor(2) as pool:
                    job = run.dispatch({0: pool, 1: pool}, cancelled, time.monotonic()-.102,
                                       (0, "steady", "control", 738))
                    with self.assertRaisesRegex(RuntimeError, "launch delay"):
                        job.result(timeout=2)
                    raise RuntimeError("later cleanup failure")
            error = json.loads(Path("first-error.json").read_text())
            self.assertEqual(error["key"], 738)
            self.assertIn("call_ns", error["reason"])
            self.assertIn("at_stop", error)
            slots = json.loads(Path("last-slots.json").read_text())
            self.assertEqual(len(slots), 1)
            self.assertEqual(len(slots[0]["timers"]), 2)
            self.assertEqual(slots[0]["delivery"], "unsent")

    def test_write_crossing_limit_stops_with_delivery_evidence(self):
        slot = example()
        conn = timing.LoadConnection(slot, timing.StopSignal())
        conn.sock = Mock()
        with patch.object(timing.time, "monotonic_ns", side_effect=[1_100_000_000, 1_100_000_001]):
            with self.assertRaisesRegex(RuntimeError, "unverified launch"):
                conn.send(b"request")
        conn.sock.sendall.assert_called_once()
        self.assertEqual(slot["delivery"], "written")

    def test_failure_survives_ring_eviction(self):
        with tempfile.TemporaryDirectory() as directory, chdir(directory):
            stop = timing.StopSignal()
            failing, slow = example(), dict(example(), key=739)
            stop.outstanding[object()] = slow
            stop.recent.extend([failing, slow])
            stop.recent.extend(dict(example(), key=i) for i in range(100))
            stop.fail(TimeoutError("test"), failing)
            stop.dump()
            slots = json.loads(Path("last-slots.json").read_text())
            self.assertEqual(len(slots), 98)
            self.assertEqual({s["key"] for s in slots}, set(range(4, 100)) | {738, 739})

    def test_probe_cancellation_during_connect(self):
        stop = timing.StopSignal()
        conn = monitor.ProbeConnection("target", 1, stop)
        wire = Mock()

        def connect():
            conn.sock = wire
            stop.set()

        with patch.object(conn, "connect", side_effect=connect):
            with self.assertRaisesRegex(RuntimeError, "stop probe"):
                conn.send(b"request")
        wire.sendall.assert_not_called()

    def test_admin_failure_stops_before_settle(self):
        with tempfile.TemporaryDirectory() as directory, chdir(directory):
            stop = timing.StopSignal()
            with ThreadPoolExecutor(1) as pool:
                run.submit_admin(pool, stop, int, "invalid")
                self.assertTrue(stop.wait(2))
            self.assertIsInstance(stop.cause, ValueError)

    def test_scrape_intervals(self):
        rows = []
        for i in range(20):
            start = i*10**9
            stats = {r: dict(pid=1, birth=1, rss=i, goroutines=0, fd=0,
                             scrape_start_ns=start+1, scrape_end_ns=start+2)
                     for r in set(monitor.PORT) | {"load", "mysql", "redis"}}
            rows.append(dict(seq=i, mono=i, utc=i, boot="test", sample_end_ns=start+3,
                             processes=stats, free=6*1024**3, working=0))
        self.assertEqual(verify.continuity(9, 10, rows, True)["idle"]["task"]["rss"], 8)
        rows[7]["sample_end_ns"] = 8*10**9+1
        with self.assertRaisesRegex(ValueError, "overlapping samples"):
            verify.continuity(9, 10, rows, True)
        rows[7]["sample_end_ns"] = 7*10**9+1
        with self.assertRaisesRegex(ValueError, "invalid service interval"):
            verify.continuity(9, 10, rows, True)

    def test_unexpected_status_stops_load(self):
        def deadline(slot, stop, offset, phase, role, key):
            slot["delivery"] = "reply"
            return phase, role, key, offset, 1, 201, 504, "deadline"

        plan = [(0, None, [(0, "steady", "target", 8026)])]
        with tempfile.TemporaryDirectory() as directory, chdir(directory), \
                patch.object(run, "guard"), patch.object(run, "schedule", return_value=plan), \
                patch.object(run, "send", side_effect=deadline):
            with self.assertRaisesRegex(ValueError, "504"):
                run.run_load("smoke", 1)
            failure = json.loads(Path("first-error.json").read_text())
            self.assertEqual((failure["role"], failure["key"]), ("target", 8026))
            self.assertIn("504", Path("requests.csv").read_text())
            self.assertFalse(Path("end.json").exists())

    def test_only_one_write(self):
        hits = []

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                hits.append(self.path)
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"738")

            def log_message(self, *args):
                pass

        with tempfile.TemporaryDirectory() as directory, chdir(directory), \
                HTTPServer(("127.0.0.1", 0), Handler) as server, \
                patch.dict(timing.PORT, control=server.server_port):
            server.timeout = 2
            worker = threading.Thread(target=server.handle_request)
            worker.start()
            cancelled = timing.StopSignal()
            try:
                with ThreadPoolExecutor(4) as pool:
                    job = run.dispatch(dict.fromkeys(range(4), pool), cancelled, time.monotonic()+.05,
                                       (0, "steady", "control", 738))
                    row = job.result(timeout=4)
            finally:
                worker.join(3)
            self.assertEqual(row[-2:], (200, "738"))
            self.assertEqual(hits, ["/q999/x?id=738"])
            slot = cancelled.recent[0]
            self.assertEqual(len(slot["timers"]), 4)
            self.assertEqual(slot["delivery"], "reply")
            times = [slot[k+"_ns"] for k in ("queued", "planned", "claimed", "call", "connect",
                                              "connected", "write_gate", "written", "headers", "read")]
            self.assertEqual(times, sorted(times))
            self.assertEqual(row[4], (slot["written_ns"]-slot["planned_ns"])/1e6)


if __name__ == "__main__":
    unittest.main()
