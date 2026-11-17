# M4 billing vectors

Generated and verified by `python3 -I shared/tools/m34_ref.py`. Rounding `round2(x) = floor(x*100 + 0.5)/100` (half up on the float).
Operation order matters for exact agreement: monthly = `price * rate / cycle_months` (left to right), totals are sums of the unrounded values.

## `cases.jsonl`
One JSON object per line, `kind` selects the check.

### `convert`
`{"base","rates":{"USD":7.12},"items":[{"id","price","currency","cycle_months"}],"expect":{...}}`
* rate of a currency = how many `base` units one unit costs; `rate[base]` is always 1.
* an item whose currency has no rate is excluded from everything and its currency goes into `missing` (sorted, unique).
* `cycle_months == 0` = one-off: not part of the monthly figure, `monthly[id]` is `null`; the converted price is summed into `one_off_total`.
* `expect.monthly` : id -> round2(monthly) or `null`; `monthly_total` = round2(sum of unrounded monthlies); `yearly` = round2(unrounded total * 12);
  `one_off_total` = round2(sum of converted one-off prices).

### `due`
`{"next_due","cycle_months","auto_renew","today","expect":{"days_left","next_due_after"}}`
* `days_left = next_due - today` in calendar days (computed on the stored date, before advancing).
* Auto-renew advance applies only when `auto_renew && cycle_months > 0 && next_due <= today`: result = the first `add_months(next_due, k*cycle_months)`, k = 1,2,..., that is later than `today`.
  `add_months` clamps the day to the target month's last day and always starts from the *stored* date (no drift Jan 31 -> Feb 28 -> Mar 28).
  Otherwise `next_due_after == next_due` (non-auto-renew keeps its date and is shown as "已过期 N 天").

### `remind`
`{"today","next_due","auto_renew","remind_days":[7,3,1],"notified":["2026-11-19:7"],"expect":{"fire","mark"}}`
* `notified` keys are `<next_due>:<N>`. Auto-renew servers never fire.
* satisfied tiers = distinct N in `remind_days` with `days_left <= N` whose key is not in `notified`. `fire` = the smallest satisfied tier (the tightest; `null` if none),
  `mark` = all satisfied tiers ascending: every one of them is recorded as notified so looser tiers do not fire later.
* A renewal (new `next_due`) changes the key, so old records are inert.
* Notification text (not vector-tested): `days_left > 0` -> "<名称> 还有 N 天到期" with N = days_left; `0` -> "<名称> 今天到期"; `< 0` -> "<名称> 已过期 N 天".

Settings keys: `billing.base` (default "CNY"), `billing.rates` (JSON object), `billing.notified` (JSON object serverID -> list of keys).
