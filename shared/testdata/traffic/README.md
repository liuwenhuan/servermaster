# M4 traffic vectors

Generated and verified by `python3 -I shared/tools/m34_ref.py`. All times in the vectors are **local wall-clock** strings (`2026-11-12T10:00:00`, no zone):
implementations parse them as wall-clock times (for example in UTC) so the results do not depend on the machine's zone.
Byte counts are integers; `rint(x) = floor(x + 0.5)`.

## `cases.jsonl` (`kind` selects the check)

### `period`
`{"billing_day","at","expect":{"start","end"}}` : the billing period containing `at`. A period starts at 00:00 on `min(billing_day, days_in_month)` of a month
and ends where the next month's period starts (`end` is exclusive). `at` before this month's start day belongs to the period that started the month before.

### `used`
`{"mode","rx","tx","expect":{"used"}}` : `both` = rx+tx, `out` = tx, `max` = max(rx,tx), computed on the period totals.

### `accumulate`
`{"billing_day","samples":[{"at","iface","boot","rx","tx"}],"expect":{"periods":{"<start>":{"rx","tx"}},"state":{"<iface>":{"boot","rx","tx"}}}}`
Samples are processed in order; state is per interface (`traffic_counter`). For every sample the period row of `period_start(at)` is created (zero) if it does not exist yet.
Then, per direction separately (rx and tx):
* first sample of that iface: increment 0;
* `boot` differs from the stored one: increment = the current counter;
* same boot and counter < stored: increment = the current counter (reset/wrap);
* otherwise: increment = counter - stored.
The increment is added to the period of the *sample's* time (an increment crossing a period boundary is credited entirely to the new period), and the stored state is replaced by the sample.
`periods` is the server total over all ifaces; `state` is the final state.

### `predict`
`{"used","billing_day","now","expect":{"projected"}}` : `projected = rint(used / elapsed_fraction)` where `elapsed_fraction = (now - period_start) / (period_end - period_start)` (wall-clock seconds).
`null` when `used <= 0`, when `now - period_start <= 0`, or when `period_end - now < 3600 s`.

### `threshold`
`{"quota","used","tiers":[80,95],"notified":[80],"expect":{"fire","mark"}}` : tier T is crossed when `used*100 >= quota*T` (integers). Satisfied = crossed and not in `notified`.
`fire` = the **highest** satisfied tier (`null` if none or quota <= 0), `mark` = all satisfied tiers ascending. Persisted under setting `traffic.notified` as keys `<server>:<period_start>:<T>`.

### `calibrate`
`{"mode","rx","tx","used","expect":{"rx","tx"}}` : the user types the provider's "used" figure (in the billing mode's metric); the stored period totals become:
* `out`: `rx` unchanged, `tx = used`;
* `both`: scale proportionally, `rx' = rint(rx * used / (rx+tx))` (float ops in that order), `tx' = used - rx'`; both zero -> `rx'=0, tx'=used`;
* `max`: `rx' = rint(rx * used / max(rx,tx))`, `tx' = rint(tx * used / max(rx,tx))`; both zero -> `rx'=0, tx'=used`.
Afterwards the row has `source = manual`, `calibrated_at = now`, and counter increments keep adding on top. A vnstat reading overwrites the row the same way (`source = vnstat`).
