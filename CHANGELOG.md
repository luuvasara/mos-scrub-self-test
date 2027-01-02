# Changelog

## Unreleased

- A finding stays in the results file when its pool or disk is gone, and says that it is not there now.
- Data errors ZFS names are still shown as an error after a resilver, a stopped or a paused scrub.

## 2027.101.1

- Your settings stay when the plugin is installed over itself: the package no longer brings a settings file, the defaults are in the program.
- The package takes its homepage, author and support link from the hub entry.

## 2026.1231.2

- Words in tinted boxes are written in the text colour, so that they can be read in the light theme too (orange on light orange was 2.1:1). The tint and the icon keep the colour.
- The Plugins page shows a picture for the plugin instead of a one-colour symbol.

## 2026.1231.1

- A press anywhere on a pool's or disk's row asks whether to start the scrub or short self-test.
- The icon of a row says its state on hover, focus and touch, and each list has a legend.
- Every second row is lightly shaded.

## 2026.1229.1

- First version: ZFS scrub schedule, disk self-tests, results of ZFS and Btrfs scrubs and of self-tests, notifications and a results file.
