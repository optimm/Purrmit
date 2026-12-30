"""Low-overhead macOS resource checks for an unattended training run."""

import math
import re
import subprocess
import time


MAX_BATTERY_MINUTES = 30
MIN_BATTERY_PERCENT = 22
DEFAULT_BATTERY_MINUTES = 15
DEFAULT_BATTERY_PERCENT = 50
DEFAULT_SWAP_GROWTH_MIB = 256


class GuardTriggered(RuntimeError):
    """Training must stop or cannot safely start."""


def _probe(*command):
    try:
        return subprocess.check_output(
            command, encoding="utf-8", stderr=subprocess.STDOUT, timeout=2,
        )
    except (OSError, subprocess.SubprocessError, UnicodeError) as error:
        raise GuardTriggered(f"cannot read macOS resource status from {command[0]}") from error


def _power_state():
    output = _probe("/usr/bin/pmset", "-g", "batt")
    source = re.search(r"^Now drawing from '([^']+)'", output, re.MULTILINE)
    if source and source[1] == "AC Power":
        return False, None
    if source and source[1] == "Battery Power":
        charge = re.search(r"\bInternalBattery[^\n]*?\b(\d{1,3})%;", output)
        if charge and 0 <= int(charge[1]) <= 100:
            return True, int(charge[1])
    raise GuardTriggered("cannot determine macOS power source or battery charge")


def _swap_used_mib():
    output = _probe("/usr/sbin/sysctl", "kern.memorystatus_vm_pressure_level", "vm.swapusage")
    pressure = re.search(r"^kern\.memorystatus_vm_pressure_level:\s*(\d+)\s*$", output, re.MULTILINE)
    if not pressure:
        raise GuardTriggered("cannot determine macOS memory pressure")
    if int(pressure[1]) != 1:
        raise GuardTriggered(f"macOS memory pressure is elevated (level {pressure[1]})")

    used = re.search(r"^vm\.swapusage:.*?\bused\s*=\s*(\d+(?:\.\d+)?)\s*([BKMGTP])\b", output, re.MULTILINE)
    if not used:
        raise GuardTriggered("cannot determine macOS swap usage")
    return float(used[1]) * 1024 ** ("BKMGTP".index(used[2]) - 2)


def _check_thermal():
    output = _probe("/usr/bin/pmset", "-g", "therm")
    for label in ("thermal", "performance"):
        warning = re.search(rf"^\s*{label} warning level\s*[:=]\s*(\d+)\s*$",
                            output, re.MULTILINE | re.IGNORECASE)
        if warning:
            if int(warning[1]) != 0:
                raise GuardTriggered(f"macOS {label} warning (level {warning[1]})")
        elif f"No {label} warning level has been recorded" not in output:
            raise GuardTriggered(f"cannot determine macOS {label} warning level")

    speed_limit = re.search(r"^\s*CPU_Speed_Limit\s*=\s*(\d+)", output, re.MULTILINE)
    scheduler_limit = re.search(r"^\s*CPU_Scheduler_Limit\s*=\s*(\d+)", output, re.MULTILINE)
    if any(limit and int(limit[1]) < 100 for limit in (speed_limit, scheduler_limit)):
        raise GuardTriggered("macOS has limited CPU performance")


class TrainingGuard:
    """Check before launch and poll during work. Reuse for all trials in a run."""

    def __init__(
        self, *, allow_battery=False, max_battery_minutes=DEFAULT_BATTERY_MINUTES,
        min_battery_percent=DEFAULT_BATTERY_PERCENT, max_swap_growth_mib=DEFAULT_SWAP_GROWTH_MIB,
        check_interval=5,
    ):
        if not 0 < max_battery_minutes <= MAX_BATTERY_MINUTES:
            raise ValueError(f"battery runtime must be between 0 and {MAX_BATTERY_MINUTES} minutes")
        if not MIN_BATTERY_PERCENT <= min_battery_percent <= 100:
            raise ValueError(f"battery reserve must be between {MIN_BATTERY_PERCENT} and 100 percent")
        if not math.isfinite(max_swap_growth_mib) or max_swap_growth_mib < 0:
            raise ValueError("swap growth limit must be finite and nonnegative")
        if not math.isfinite(check_interval) or check_interval <= 0:
            raise ValueError("resource check interval must be finite and positive")
        self.allow_battery = allow_battery
        self.max_battery_seconds = max_battery_minutes * 60
        self.min_battery_percent = min_battery_percent
        self.max_swap_growth_mib = max_swap_growth_mib
        self.check_interval = check_interval
        self._last_check = None
        self._on_battery = False
        self._battery_seconds = 0.0
        self._swap_baseline_mib = None

    def check(self, force=False):
        """Raise GuardTriggered when the run must stop."""
        now = time.monotonic()
        elapsed = 0 if self._last_check is None else now - self._last_check
        if self._on_battery and self._battery_seconds + elapsed >= self.max_battery_seconds:
            raise GuardTriggered("battery runtime limit reached")
        if not force and self._last_check is not None and elapsed < self.check_interval:
            return

        on_battery, charge = _power_state()
        if on_battery:
            if not self.allow_battery:
                raise GuardTriggered("AC power is required for training")
            if charge <= self.min_battery_percent:
                raise GuardTriggered(f"battery is at {charge}%, reserve is {self.min_battery_percent}%")
        # Charge the full interval when either sample shows battery power.
        if on_battery or self._on_battery:
            self._battery_seconds += elapsed
            if self._battery_seconds >= self.max_battery_seconds:
                raise GuardTriggered("battery runtime limit reached")

        swap_used_mib = _swap_used_mib()
        if self._swap_baseline_mib is None:
            self._swap_baseline_mib = swap_used_mib
        growth = swap_used_mib - self._swap_baseline_mib
        if growth > self.max_swap_growth_mib:
            raise GuardTriggered(f"swap use grew by {growth:.1f} MiB (limit {self.max_swap_growth_mib:g} MiB)")

        _check_thermal()
        self._on_battery = on_battery
        self._last_check = now
