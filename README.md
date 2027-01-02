<img src="images/scrub-self-test.png" alt="Scrub and Self-Test icon" width="96" align="right">

# Scrub and Self-Test (mos-scrub-self-test) for MOS

Scheduled ZFS scrubs and disk self-tests, one job at a time. The plugin tells you
through MOS's own notifications what it found.

## Why this plugin

Damaged data and failing drives are found while there is still a good copy only if something reads the disks now and then. In a file nobody opens, damage may stay unseen for years, until the good copy is gone too. MOS 0.6.4 schedules Btrfs scrubs, but has no schedule for ZFS scrubs or for disk self-tests.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-1-dark.png">
  <img src="images/screenshot-1.png" alt="Scrub and Self-Test page: each pool with the result of its last scrub, one with errors and what to do about it">
</picture>

*The last result of every pool in one place, with what to do when something is wrong.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-2-dark.png">
  <img src="images/screenshot-2.png" alt="Disks with their last SMART self-test result and buttons to start a test">
</picture>

*A short self-test can be started per disk; sleeping disks are left asleep.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-3-dark.png">
  <img src="images/screenshot-3.png" alt="Schedule settings: how often pools are scrubbed and disks tested, and at what time of night">
</picture>

*Scrubs and tests run at night on the schedule you set, one at a time.*

- **ZFS scrubs** every 1, 2 or 3 months. MOS schedules Btrfs scrubs itself on its
  Pools page; here their results are only read.
- **Disk self-tests**: short weekly or every 2 weeks, long every 1, 3 or 6 months.
- **Results read from the tools themselves**: `zpool status`, `btrfs scrub
  status` and `smartctl`. A scrub or test that was stopped before the end is
  never shown as a success.

Everything is off until you save the page. Nothing runs at install.

## Install

In MOS: Hub, then add the repository
<https://github.com/luuvasara/mos-templates> and install **Scrub and Self-Test**.

## What it does and does not

| Situation | What happens |
|---|---|
| A scrub, resilver, balance, parity check, SnapRAID run or self-test is under way | Nothing new is started. |
| A disk sleeps and "Leave sleeping disks asleep" is on | It is not woken: its test waits for a night when it is awake. |
| The server was off at the start time | A notification says so; the job runs once, on a following night. |
| The [Power schedule](https://github.com/luuvasara/mos-power-schedule) plugin would switch off before the job ends | The job is not started, and you are told. Only when the drive or pool gives a time estimate. |
| The server restarts during a scrub | ZFS goes on by itself; the plugin reads how it ends. |
| The server restarts during a self-test | The drive records the test as stopped, and you are told. |
| A disk cannot be asked (virtual disk, some USB boxes) | It is listed with the reason, and no test is offered. |

Jobs start between the start time and four hours after it. A job that runs
longer is left to run.

## Notifications and the results file

One notification per new problem; the same one is not repeated, and a later good
result says "well again". A finding stays until such a good result, also when its pool or disk is not there
any more (it then says so; if you took it out on purpose, ignore the finding in Server Checkup). Data errors that
`zpool status` names stay an error after a resilver. What is open is also written to
`/boot/optional/plugins/scrub-self-test/results.json`: a list of problems, each
with a key, title, level, what happened and what to do.

[Server Checkup](https://github.com/luuvasara/mos-server-checkup), if installed, shows the
open findings on its page too.

## Limits

- Long self-tests of NVMe drives, and some USB or SAS drives, give no time
  estimate, so they are not checked against a planned switch-off.
- ZFS tells no estimate for a scrub before it runs; the duration of the last one
  is used.
- A disk that is asleep every night at the start time is never tested while
  sleeping disks are left asleep. The page says so.

## Build and test

`./test.sh` runs the checks in a container; `./build.sh` builds the packages.
The plugin's name is set in `name.sh`, and written out again in `page/plugin.config.js`,
which MOS reads as text; a test compares the two.

GPL-2.0.
