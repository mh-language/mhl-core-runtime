//! SqlDb runs free-form data queries (DQL) against a SQLite file and returns
//! rows as JSON-friendly objects. "DQL only" is enforced in depth:
//!
//!   - with `read_only` (the default) the file is opened with
//!     SQLITE_OPEN_READ_ONLY — attached databases inherit it — and
//!     `PRAGMA query_only = ON` is set, so SQLite itself rejects any write;
//!   - every call prepares exactly one statement (rusqlite refuses a string
//!     with a trailing second statement), so `;`-stacking fails;
//!   - the caller passes values as args bound to `?1`/`$1`, `?2`/`$2`, … —
//!     the workflow never interpolates a value into the SQL text.
//!
//! `exec`/`execScript` (DML/DDL) are available only when `read_only` is false.

use std::fs;
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use base64::Engine;
use rusqlite::types::{Value as SqlValue, ValueRef};
use rusqlite::{Connection, OpenFlags, Statement};
use serde_json::{Map, Value};

const DEFAULT_MAX_ROWS: u64 = 10_000;
const DEFAULT_BUSY_TIMEOUT_MS: u64 = 5_000;

pub struct SqlConfig {
    pub path: String,
    pub read_only: bool,
    pub max_rows: u64,
    pub busy_timeout_ms: u64,
    pub statement_timeout_ms: u64,
}

pub struct SqlDb {
    conn: Connection,
    read_only: bool,
    max_rows: u64,
    statement_timeout: Option<Duration>,
    deadline: Arc<Mutex<Option<Instant>>>,
}

type Row = Map<String, Value>;

impl SqlDb {
    pub fn open(cfg: &SqlConfig) -> Result<Self, String> {
        let path = cfg.path.trim();
        if path.is_empty() {
            return Err("sql-sqlite: `path` is required".into());
        }
        let flags = if cfg.read_only {
            OpenFlags::SQLITE_OPEN_READ_ONLY | OpenFlags::SQLITE_OPEN_NO_MUTEX
        } else {
            if let Some(dir) = Path::new(path).parent().filter(|d| !d.as_os_str().is_empty()) {
                fs::create_dir_all(dir).map_err(|e| format!("sql-sqlite: create {}: {e}", dir.display()))?;
            }
            OpenFlags::SQLITE_OPEN_READ_WRITE
                | OpenFlags::SQLITE_OPEN_CREATE
                | OpenFlags::SQLITE_OPEN_NO_MUTEX
        };
        let conn =
            Connection::open_with_flags(path, flags).map_err(|e| format!("sql-sqlite: open {path}: {e}"))?;

        let busy = if cfg.busy_timeout_ms > 0 {
            cfg.busy_timeout_ms
        } else {
            DEFAULT_BUSY_TIMEOUT_MS
        };
        conn.busy_timeout(Duration::from_millis(busy)).map_err(wrap)?;
        conn.pragma_update(None, "foreign_keys", true).map_err(wrap)?;
        if cfg.read_only {
            conn.pragma_update(None, "query_only", true).map_err(wrap)?;
        }
        // Fail at init, not on the first query, when the file is not a database.
        conn.query_row("SELECT count(*) FROM sqlite_schema", [], |_| Ok(()))
            .map_err(|e| format!("sql-sqlite: open {path}: {e}"))?;

        let deadline: Arc<Mutex<Option<Instant>>> = Arc::default();
        let statement_timeout =
            (cfg.statement_timeout_ms > 0).then(|| Duration::from_millis(cfg.statement_timeout_ms));
        if statement_timeout.is_some() {
            let d = Arc::clone(&deadline);
            // Returning true interrupts the running statement (SQLITE_INTERRUPT).
            conn.progress_handler(
                1_000,
                Some(move || d.lock().unwrap().is_some_and(|t| Instant::now() >= t)),
            )
            .map_err(wrap)?;
        }

        let max_rows = if cfg.max_rows == 0 {
            DEFAULT_MAX_ROWS
        } else {
            cfg.max_rows
        };
        Ok(SqlDb {
            conn,
            read_only: cfg.read_only,
            max_rows,
            statement_timeout,
            deadline,
        })
    }

    /// Runs one statement and returns every row as an object keyed by column
    /// name, in column order.
    pub fn query(&self, sql: &str, args: &[Value]) -> Result<Vec<Value>, String> {
        self.timed(|| {
            let mut stmt = self.conn.prepare(sql).map_err(wrap)?;
            bind(&mut stmt, args)?;
            let cols = columns(&stmt);
            let mut rows = stmt.raw_query();
            let mut out = Vec::new();
            while let Some(row) = rows.next().map_err(wrap)? {
                if out.len() as u64 >= self.max_rows {
                    return Err(format!(
                        "sql-sqlite: result exceeded max_rows={} — add a LIMIT (or raise max_rows)",
                        self.max_rows
                    ));
                }
                let mut obj = Row::with_capacity(cols.len());
                for (i, (name, json_col)) in cols.iter().enumerate() {
                    obj.insert(name.clone(), to_json(row.get_ref(i).map_err(wrap)?, *json_col));
                }
                out.push(Value::Object(obj));
            }
            Ok(out)
        })
    }

    /// The first row, or None when the query yields none.
    pub fn query_row(&self, sql: &str, args: &[Value]) -> Result<Option<Row>, String> {
        self.timed(|| {
            let mut stmt = self.conn.prepare(sql).map_err(wrap)?;
            bind(&mut stmt, args)?;
            let cols = columns(&stmt);
            let mut rows = stmt.raw_query();
            let Some(row) = rows.next().map_err(wrap)? else {
                return Ok(None);
            };
            let mut obj = Row::with_capacity(cols.len());
            for (i, (name, json_col)) in cols.iter().enumerate() {
                obj.insert(name.clone(), to_json(row.get_ref(i).map_err(wrap)?, *json_col));
            }
            Ok(Some(obj))
        })
    }

    /// The first column of the first row, or null.
    pub fn query_value(&self, sql: &str, args: &[Value]) -> Result<Value, String> {
        self.timed(|| {
            let mut stmt = self.conn.prepare(sql).map_err(wrap)?;
            bind(&mut stmt, args)?;
            let json_col = columns(&stmt).first().is_some_and(|c| c.1);
            let mut rows = stmt.raw_query();
            match rows.next().map_err(wrap)? {
                Some(row) if row.as_ref().column_count() > 0 => {
                    Ok(to_json(row.get_ref(0).map_err(wrap)?, json_col))
                }
                _ => Ok(Value::Null),
            }
        })
    }

    /// Runs a single DML/DDL statement and returns the affected-row count.
    /// Refused unless read_only was explicitly set to false.
    pub fn exec(&self, sql: &str, args: &[Value]) -> Result<u64, String> {
        if self.read_only {
            return Err("sql-sqlite: exec is disabled (read_only: true) — this extension is for DQL".into());
        }
        self.timed(|| {
            let mut stmt = self.conn.prepare(sql).map_err(wrap)?;
            bind(&mut stmt, args)?;
            stmt.raw_execute().map(|n| n as u64).map_err(wrap)
        })
    }

    /// Runs a multi-statement DDL/DML script inside a single transaction:
    /// every statement commits together, or none do (rollback on the first
    /// error). No bind parameters. Refused unless read_only is false.
    pub fn exec_script(&self, script: &str) -> Result<u64, String> {
        if self.read_only {
            return Err("sql-sqlite: execScript is disabled (read_only: true)".into());
        }
        self.timed(|| {
            let before = self.conn.total_changes();
            let tx = self.conn.unchecked_transaction().map_err(wrap)?;
            tx.execute_batch(script).map_err(wrap)?;
            tx.commit().map_err(wrap)?;
            Ok(self.conn.total_changes().saturating_sub(before))
        })
    }

    /// Arms the statement_timeout deadline around one operation.
    fn timed<T>(&self, f: impl FnOnce() -> Result<T, String>) -> Result<T, String> {
        let Some(limit) = self.statement_timeout else {
            return f();
        };
        *self.deadline.lock().unwrap() = Some(Instant::now() + limit);
        let res = f();
        *self.deadline.lock().unwrap() = None;
        res.map_err(|e| {
            if e.contains("interrupted") {
                format!(
                    "sql-sqlite: statement exceeded statement_timeout_ms={}",
                    limit.as_millis()
                )
            } else {
                e
            }
        })
    }
}

/// Binds args to the statement's parameters. `?NNN`, `$NNN`, `:NNN` and
/// `@NNN` pick arg NNN (1-based, so `$1` and `?1` may repeat or appear out of
/// order); plain `?` and non-numeric names take their positional index.
fn bind(stmt: &mut Statement<'_>, args: &[Value]) -> Result<(), String> {
    let mut want = 0;
    for i in 1..=stmt.parameter_count() {
        let idx = stmt
            .parameter_name(i)
            .and_then(|n| n.get(1..)?.parse::<usize>().ok())
            .filter(|&n| n > 0)
            .unwrap_or(i);
        want = want.max(idx);
        if let Some(v) = args.get(idx - 1) {
            stmt.raw_bind_parameter(i, to_sql(v)).map_err(wrap)?;
        }
    }
    if want != args.len() {
        return Err(format!(
            "sql-sqlite: statement expects {want} argument(s), got {}",
            args.len()
        ));
    }
    Ok(())
}

/// Column names, and whether each was declared JSON (its text is then parsed
/// into a nested value, like jsonb in mhl.data.postgres).
fn columns(stmt: &Statement<'_>) -> Vec<(String, bool)> {
    stmt.columns()
        .iter()
        .map(|c| {
            let json = c.decl_type().is_some_and(|t| t.eq_ignore_ascii_case("json"));
            (c.name().to_string(), json)
        })
        .collect()
}

fn to_sql(v: &Value) -> SqlValue {
    match v {
        Value::Null => SqlValue::Null,
        Value::Bool(b) => SqlValue::Integer(*b as i64),
        Value::Number(n) => match n.as_i64() {
            Some(i) => SqlValue::Integer(i),
            None => SqlValue::Real(n.as_f64().unwrap_or(f64::NAN)),
        },
        Value::String(s) => SqlValue::Text(s.clone()),
        // Arrays/objects bind as JSON text, ready for SQLite's json functions.
        other => SqlValue::Text(other.to_string()),
    }
}

fn to_json(v: ValueRef<'_>, json_col: bool) -> Value {
    match v {
        ValueRef::Null => Value::Null,
        ValueRef::Integer(i) => i.into(),
        // NaN/±Inf have no JSON form.
        ValueRef::Real(f) => serde_json::Number::from_f64(f).map_or(Value::Null, Value::Number),
        ValueRef::Text(t) => {
            let s = String::from_utf8_lossy(t);
            if json_col && let Ok(parsed) = serde_json::from_str(&s) {
                return parsed;
            }
            Value::String(s.into_owned())
        }
        ValueRef::Blob(b) => base64::engine::general_purpose::STANDARD.encode(b).into(),
    }
}

fn wrap(e: rusqlite::Error) -> String {
    format!("sql-sqlite: {e}")
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn open(dir: &tempfile::TempDir, read_only: bool) -> SqlDb {
        SqlDb::open(&SqlConfig {
            path: dir.path().join("t.db").to_string_lossy().into_owned(),
            read_only,
            max_rows: 0,
            busy_timeout_ms: 0,
            statement_timeout_ms: 0,
        })
        .unwrap()
    }

    fn seeded() -> tempfile::TempDir {
        let dir = tempfile::tempdir().unwrap();
        let rw = open(&dir, false);
        rw.exec_script(
            "CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT, score REAL, tags JSON, pic BLOB);
             INSERT INTO people (name, score, tags, pic) VALUES
               ('Ana', 91.5, '[\"lead\",\"eu\"]', x'0102'),
               ('Bo', 70, '{\"k\":1}', NULL);",
        )
        .unwrap();
        dir
    }

    #[test]
    fn rows_are_objects_in_column_order() {
        let dir = seeded();
        let db = open(&dir, true);
        let rows = db
            .query("SELECT name, score, tags, pic FROM people ORDER BY id", &[])
            .unwrap();
        assert_eq!(
            Value::Array(rows).to_string(),
            r#"[{"name":"Ana","score":91.5,"tags":["lead","eu"],"pic":"AQI="},{"name":"Bo","score":70.0,"tags":{"k":1},"pic":null}]"#
        );
    }

    #[test]
    fn numbered_params_bind_by_number() {
        let dir = seeded();
        let db = open(&dir, true);
        let v = db
            .query_value("SELECT ?2 || '-' || $1 || '-' || ?2", &[json!("a"), json!("b")])
            .unwrap();
        assert_eq!(v, json!("b-a-b"));
        let row = db.query_row(
            "SELECT name FROM people WHERE score > ? AND name <> ?",
            &[json!(80), json!("x")],
        );
        assert_eq!(row.unwrap().unwrap()["name"], json!("Ana"));
        assert!(
            db.query_value("SELECT ?1", &[])
                .unwrap_err()
                .contains("expects 1 argument")
        );
        assert!(
            db.query_value("SELECT 1", &[json!(1)])
                .unwrap_err()
                .contains("expects 0 argument")
        );
    }

    #[test]
    fn read_only_rejects_writes_and_stacking() {
        let dir = seeded();
        let db = open(&dir, true);
        let err = db
            .query("INSERT INTO people (name) VALUES ('mallory') RETURNING id", &[])
            .unwrap_err();
        assert!(err.contains("readonly") || err.contains("read-only"), "{err}");
        assert!(
            db.exec("DELETE FROM people", &[])
                .unwrap_err()
                .contains("read_only: true")
        );
        assert!(
            db.exec_script("DELETE FROM people")
                .unwrap_err()
                .contains("read_only: true")
        );
        assert!(db.query("SELECT 1; DELETE FROM people", &[]).is_err());
        assert_eq!(
            db.query_value("SELECT count(*) FROM people", &[]).unwrap(),
            json!(2)
        );
    }

    #[test]
    fn read_only_requires_existing_file() {
        let dir = tempfile::tempdir().unwrap();
        let err = SqlDb::open(&SqlConfig {
            path: dir.path().join("missing.db").to_string_lossy().into_owned(),
            read_only: true,
            max_rows: 0,
            busy_timeout_ms: 0,
            statement_timeout_ms: 0,
        })
        .err()
        .unwrap();
        assert!(err.contains("unable to open"), "{err}");
    }

    #[test]
    fn exec_and_script_report_affected_rows() {
        let dir = seeded();
        let db = open(&dir, false);
        assert_eq!(
            db.exec("UPDATE people SET score = score + ?1", &[json!(1)])
                .unwrap(),
            2
        );
        let n =
            db.exec_script("INSERT INTO people (name) VALUES ('c'); INSERT INTO people (name) VALUES ('d');");
        assert_eq!(n.unwrap(), 2);
    }

    #[test]
    fn failed_script_rolls_back() {
        let dir = seeded();
        let db = open(&dir, false);
        assert!(
            db.exec_script("INSERT INTO people (name) VALUES ('c'); INSERT INTO nope VALUES (1);")
                .is_err()
        );
        assert_eq!(
            db.query_value("SELECT count(*) FROM people", &[]).unwrap(),
            json!(2)
        );
    }

    #[test]
    fn max_rows_guards_unbounded_selects() {
        let dir = seeded();
        let mut db = open(&dir, true);
        db.max_rows = 1;
        assert!(
            db.query("SELECT * FROM people", &[])
                .unwrap_err()
                .contains("max_rows=1")
        );
        assert!(db.query_row("SELECT * FROM people", &[]).unwrap().is_some());
    }

    #[test]
    fn statement_timeout_interrupts() {
        let dir = seeded();
        let db = SqlDb::open(&SqlConfig {
            path: dir.path().join("t.db").to_string_lossy().into_owned(),
            read_only: true,
            max_rows: 0,
            busy_timeout_ms: 0,
            statement_timeout_ms: 50,
        })
        .unwrap();
        let err = db
            .query_value(
                "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c",
                &[],
            )
            .unwrap_err();
        assert!(err.contains("statement_timeout_ms=50"), "{err}");
        assert_eq!(db.query_value("SELECT 1", &[]).unwrap(), json!(1));
    }
}
