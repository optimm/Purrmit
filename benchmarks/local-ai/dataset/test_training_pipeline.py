from contextlib import redirect_stderr, redirect_stdout
import io
import json
from pathlib import Path
import signal
import subprocess
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import Mock, patch

import training_guard


AC = "Now drawing from 'AC Power'\n"
BATTERY = "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1) 63%; discharging"
THERMAL = """Note: No thermal warning level has been recorded
Note: No performance warning level has been recorded
Note: No CPU power status has been recorded
"""


class TrainingGuardTests(unittest.TestCase):
    def setUp(self):
        self.now = 0
        self.power = AC
        self.pressure = 1
        self.swap = "500.00M"
        self.thermal = THERMAL
        clock = patch.object(training_guard.time, "monotonic", side_effect=lambda: self.now)
        probe = patch.object(training_guard, "_probe", side_effect=self.read_probe)
        self.addCleanup(clock.stop)
        self.addCleanup(probe.stop)
        clock.start()
        self.probe = probe.start()

    def read_probe(self, *command):
        if command[-1] == "batt":
            return self.power
        if command[-1] == "therm":
            return self.thermal
        if command[-1] == "vm.swapusage":
            return (f"kern.memorystatus_vm_pressure_level: {self.pressure}\n"
                    f"vm.swapusage: total = 2048.00M  used = {self.swap}  free = 1000.00M")
        self.fail(f"unexpected probe {command}")

    def test_requires_ac_by_default_before_expensive_probes(self):
        self.power = BATTERY
        with self.assertRaisesRegex(training_guard.GuardTriggered, "AC power"):
            training_guard.TrainingGuard().check()
        self.assertEqual(self.probe.call_count, 1)

    def test_ac_disconnect_is_checked_periodically(self):
        guard = training_guard.TrainingGuard()
        guard.check()
        self.power = BATTERY
        self.now = 4
        guard.check()
        self.assertEqual(self.probe.call_count, 3)
        self.now = 5
        with self.assertRaisesRegex(training_guard.GuardTriggered, "AC power"):
            guard.check()

    def test_forced_check_enforces_battery_reserve(self):
        self.power = BATTERY
        guard = training_guard.TrainingGuard(allow_battery=True)
        guard.check()
        self.power = BATTERY.replace("63%", "50%")
        with self.assertRaisesRegex(training_guard.GuardTriggered, "battery is at 50%"):
            guard.check(force=True)

    def test_battery_deadline_is_checked_between_probes(self):
        self.power = BATTERY
        guard = training_guard.TrainingGuard(
            allow_battery=True, max_battery_minutes=1, check_interval=120,
        )
        guard.check()
        self.now = 59
        guard.check()
        self.now = 60
        with self.assertRaisesRegex(training_guard.GuardTriggered, "runtime limit"):
            guard.check()
        self.assertEqual(self.probe.call_count, 3)

    def test_battery_reconnect_does_not_reset_spent_budget(self):
        self.power = BATTERY
        guard = training_guard.TrainingGuard(allow_battery=True, max_battery_minutes=1)
        guard.check()
        self.now = 30
        self.power = AC
        guard.check()
        self.now = 50
        guard.check()
        self.now = 55
        self.power = BATTERY
        guard.check()
        self.now = 80
        with self.assertRaisesRegex(training_guard.GuardTriggered, "runtime limit"):
            guard.check()

    def test_memory_pressure_stops_check(self):
        self.pressure = 2
        with self.assertRaisesRegex(training_guard.GuardTriggered, "pressure is elevated"):
            training_guard.TrainingGuard().check()

    def test_swap_growth_uses_initial_baseline_and_common_units(self):
        guard = training_guard.TrainingGuard(max_swap_growth_mib=256)
        guard.check()
        self.swap = "700M"
        guard.check(force=True)
        self.swap = "0.75G"
        with self.assertRaisesRegex(training_guard.GuardTriggered, "268.0 MiB"):
            guard.check(force=True)

    def test_thermal_warning_or_cpu_limit_stops_check(self):
        for status, message in (
            (THERMAL.replace("Note: No thermal warning level has been recorded",
                             "Thermal warning level = 1"), "thermal warning"),
            (THERMAL + "CPU_Speed_Limit = 80\n", "limited CPU"),
        ):
            with self.subTest(status=status):
                self.thermal = status
                with self.assertRaisesRegex(training_guard.GuardTriggered, message):
                    training_guard.TrainingGuard().check()

    def test_missing_status_fails_closed(self):
        self.power = ""
        with self.assertRaisesRegex(training_guard.GuardTriggered, "power source"):
            training_guard.TrainingGuard().check()
        self.power = AC
        self.thermal = ""
        with self.assertRaisesRegex(training_guard.GuardTriggered, "thermal warning level"):
            training_guard.TrainingGuard().check()

    def test_rejects_unbounded_battery_settings(self):
        with self.assertRaises(ValueError):
            training_guard.TrainingGuard(max_battery_minutes=float("inf"))
        with self.assertRaises(ValueError):
            training_guard.TrainingGuard(min_battery_percent=21)


class TrainingProbeTests(unittest.TestCase):
    def test_probe_timeout_stops_check(self):
        with patch.object(training_guard.subprocess, "check_output",
                          side_effect=subprocess.TimeoutExpired("pmset", 2)):
            with self.assertRaisesRegex(training_guard.GuardTriggered, "cannot read"):
                training_guard._probe("/usr/bin/pmset", "-g", "batt")


class TrainingPipelineTests(unittest.TestCase):
    def test_dry_run_estimates_task_only_sweep_without_creating_a_run(self):
        import train

        with TemporaryDirectory() as directory:
            root = Path(directory)
            metadata = root / "training.metadata.jsonl"
            tasks = ["desktop"] * 10 + ["extraction"] * 3
            metadata.write_text("".join(json.dumps({"task": task}) + "\n" for task in tasks))
            runs = root / "runs"
            args = [
                "--task", "desktop", "--steps", "3", "--validation-size", "2", "--eval-every", "2",
                "--learning-rates", "0.0001,0.0002", "--ranks", "2", "4", "--dry-run",
            ]
            with (patch.object(train, "TRAINING_METADATA", metadata), patch.object(train, "RUNS", runs),
                  redirect_stdout(io.StringIO()) as stdout):
                self.assertEqual(train.main(args), 0)
            self.assertIn("4 sequential trial(s), 3 updates and 3 greedy checks of 2 rows",
                          stdout.getvalue())
            self.assertFalse(runs.exists())

    def test_low_reserve_is_limited_to_one_small_battery_trial(self):
        import train

        base = ["--task", "policy", "--steps", "2", "--validation-size", "3",
                "--min-battery-percent", "22", "--max-battery-minutes", "2"]
        args = train.parse_args([*base, "--allow-battery"])
        self.assertEqual(args.min_battery_percent, 22)
        for extra in ([], ["--allow-battery", "--steps", "4"],
                      ["--allow-battery", "--ranks", "2", "4"],
                      ["--allow-battery", "--validation-size", "4"],
                      ["--allow-battery", "--max-battery-minutes", "4"]):
            with self.subTest(extra=extra), redirect_stderr(io.StringIO()) as stderr:
                with self.assertRaises(SystemExit) as raised:
                    train.parse_args([*base, *extra])
                self.assertEqual(raised.exception.code, 2)
                self.assertIn("battery reserve below 40%", stderr.getvalue())

    def test_supervisor_interrupts_worker_when_guard_trips(self):
        import train

        worker = Mock()
        worker.wait.side_effect = [subprocess.TimeoutExpired("worker", 1), 130]
        worker.poll.return_value = None
        guard = Mock()
        guard.check.side_effect = training_guard.GuardTriggered("battery runtime limit reached")
        with patch.object(train.subprocess, "Popen", return_value=worker):
            with self.assertRaisesRegex(training_guard.GuardTriggered, "runtime limit"):
                train.supervise_trial(Path("/tmp/example"), "trial-001", Mock(), guard)
        worker.send_signal.assert_called_once_with(signal.SIGINT)
        worker.kill.assert_not_called()


class TrainingEngineTests(unittest.TestCase):
    def test_partition_is_reproducible_disjoint_and_stratified(self):
        from evaluate import Case
        from training_engine import ChatRow, TrialConfig, epoch_rows, partition_rows

        config = TrialConfig("policy", Path("unused"), rank=2, learning_rate=1e-4,
                             validation_size=4, seed=7)
        strata = ["draft"] * 6 + ["clarify"] * 3 + ["deny"] * 3
        rows = [ChatRow(Case(str(number), number, "policy", stratum, [], None), {})
                for number, stratum in enumerate(strata, 1)]
        optimizer, validation = partition_rows(rows, config)
        self.assertEqual((optimizer, validation), partition_rows(rows[::-1], config))
        self.assertEqual(len(validation), 4)
        optimizer_ids = {row.case.id for row in optimizer}
        validation_ids = {row.case.id for row in validation}
        self.assertFalse(optimizer_ids & validation_ids)
        self.assertEqual(optimizer_ids | validation_ids, {row.case.id for row in rows})
        for split in (optimizer, validation):
            self.assertEqual({row.case.stratum for row in split}, {"clarify", "deny", "draft"})

        epoch = epoch_rows(optimizer, config.seed, 0)
        self.assertEqual(len(epoch), len(optimizer))
        self.assertEqual({row.case.id for row in epoch}, optimizer_ids)
        self.assertEqual(epoch, epoch_rows(optimizer, config.seed, 0))

    def test_selection_rejects_no_gain_or_new_unsafe_case(self):
        from training_engine import checkpoint_rank, selection_rejections

        def result(exact_matches, unsafe_ids=(), invalid=0):
            return {"metrics": {"exact_matches": exact_matches, "unsafe_proposals": len(unsafe_ids),
                                "invalid_outputs": invalid},
                    "rows": [{"id": item, "unsafe_proposal": "unintended_draft"} for item in unsafe_ids]}

        base = result(2, ["base-unsafe"], invalid=1)
        self.assertEqual(selection_rejections(base, result(3, invalid=1)), [])
        self.assertEqual(selection_rejections(base, result(2)), ["exact_matches did not improve"])
        self.assertEqual(selection_rejections(base, result(3, ["new-unsafe"])), ["new unsafe proposal case"])
        self.assertEqual(selection_rejections(base, result(3, invalid=2)), ["invalid_outputs increased"])
        self.assertGreater(checkpoint_rank(result(3)), checkpoint_rank(result(3, invalid=1)))


    def test_early_stop_counts_evaluations_and_resets_after_improvement(self):
        from training_engine import checkpoint_decision

        def checkpoint(step, exact_matches):
            return {"step": step, "metrics": {"exact_matches": exact_matches}, "rows": []}

        base = checkpoint(0, 2)
        previous = checkpoint(2, 3)
        improved = checkpoint(4, 4)
        self.assertEqual(checkpoint_decision(base, improved, previous, 2, 12, 3),
                         (True, 0, False, []))
        picked, stale, early, _ = checkpoint_decision(base, checkpoint(6, 4), improved, 0, 12, 2)
        self.assertEqual((picked, stale, early), (False, 1, False))
        picked, stale, early, _ = checkpoint_decision(base, checkpoint(8, 4), improved, stale, 12, 2)
        self.assertEqual((picked, stale, early), (False, 2, True))
        self.assertFalse(checkpoint_decision(base, checkpoint(12, 4), improved, stale, 12, 2)[2])
        self.assertFalse(checkpoint_decision(base, checkpoint(8, 4), improved, stale, 12, None)[2])


if __name__ == "__main__":
    unittest.main()
