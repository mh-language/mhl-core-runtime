# refined_strings

`path`, `url`, `datetime` and `date` are strings that say what they hold. None is a
distinct type: a `string` is accepted where one is declared and the reverse, and every
string method works on the value. A `path` is a file or directory path and is never
checked. The other three are checked wherever a typed value is (a tool call, an input, a
typed result): a `url` must be absolute, with a scheme and a host; a `datetime` must be
RFC 3339 with its offset, as `time.now()` returns it; a `date` must be `YYYY-MM-DD`. An
input schema shows them as `"format"`: `"path"`, `"uri"`, `"date-time"`, `"date"`, so a
form can offer a file picker or a calendar.

`int` is the same idea for a number: a `number` checked to have no fraction, shown as
`"type": "integer"`.

- [int.mh](int.mh) — on tool-method params and returns and as a field of a type; `2.5`
  is refused, and a division is made whole with `.floor()`/`.ceil()` to stay an `int`
- [path_and_url.mh](path_and_url.mh) — both on tool-method params and as fields of a
  type; a bare host is refused as a `url`, a number as a `path`
- [datetime_and_date.mh](datetime_and_date.mh) — both on tool-method params and returns
  and as fields of a type; a text without an offset is refused as a `datetime`, a
  `dd/MM/yyyy` text as a `date`; `time.*` reads a `date` as its midnight UTC
