//! mhl-sql-sqlite is an official `data`-kind mhl extension: it runs free-form
//! data queries (DQL) against a local SQLite file from a `.mh` workflow and
//! returns rows as JSON objects.
//!
//! It is NOT the `state` KV backend (see mhl.state.sqlite). Different kind, so
//! both can be installed at once — even pointed at the same file.
//!
//! ```mhl
//! extension data Db {
//!     path:      "data/app.db"
//!     read_only: true          // default — DQL only; SQLite rejects writes
//!     max_rows:  10000         // guard against unbounded SELECTs
//! }
//!
//! pipeline Enrich {
//!     step pull {
//!         var users = Db.query(
//!             "SELECT id, email, plan FROM users WHERE org = ?1 AND active = ?2",
//!             orgId, true)
//!         log(users)   // [{"id":1,"email":"...","plan":"pro"}, ...]
//!     }
//! }
//! ```
//!
//! Methods: query(sql, ...args) -> [object] · queryRow -> object|null ·
//! queryValue -> any · exec(sql, ...args) -> int (single statement) ·
//! execScript(sql) -> int (multi-statement DDL/DML in one transaction). exec
//! and execScript work only when read_only is false. The first arg is the SQL;
//! the rest bind to ?1/$1, ?2/$2, … — a value is never interpolated.
//!
//! Wire contract: newline-delimited JSON-RPC on stdin/stdout (`initialize`,
//! `call`, `shutdown`). Calls are handled in arrival order — SQLite serializes
//! writers anyway, and responses are matched by id.
//!
//! The runtime runs one sidecar per package for every declaration of its
//! kind, and sends each call the declaration's resolved properties. Each
//! distinct set of connection properties (`path`, `read_only`, `max_rows`,
//! `busy_timeout_ms`, `statement_timeout_ms`) gets its own connection, so two
//! declarations never share a file or a mode, and a `path` computed anew is
//! honoured on the call that computes it.

mod sql;

use std::collections::HashMap;
use std::fs::{File, OpenOptions};
use std::io::{self, BufRead, Write};
use std::time::{Instant, SystemTime, UNIX_EPOCH};

use serde_json::{Map, Value, json};

use sql::{SqlConfig, SqlDb};

const EXT_ID: &str = "mhl.data.sqlite";
const EXT_VERSION: &str = env!("CARGO_PKG_VERSION");
const API_VERSION: &str = "1";

fn main() {
    let stdin = io::stdin();
    let mut out = io::stdout().lock();
    let mut s = Server::default();

    for line in stdin.lock().lines() {
        let Ok(line) = line else { break };
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        let Ok(msg) = serde_json::from_str::<Value>(line) else {
            continue;
        };
        let id = msg.get("id").cloned().unwrap_or(Value::Null);
        let params = msg.get("params").cloned().unwrap_or(Value::Null);

        let reply = match msg.get("method").and_then(Value::as_str) {
            Some("initialize") => json!({
                "id": id,
                "result": {
                    "api_version": API_VERSION,
                    "extension": {"id": EXT_ID, "version": EXT_VERSION},
                },
            }),
            Some("call") => match s.handle_call(&params) {
                Ok(result) => json!({"id": id, "result": result}),
                Err(message) => json!({"id": id, "error": {"message": message}}),
            },
            Some("shutdown") => {
                s.shutdown("notify");
                return;
            }
            _ => continue,
        };
        let _ = writeln!(out, "{reply}");
        let _ = out.flush();
    }
    s.shutdown("eof");
}

/// Most connections the sidecar keeps open. One per declaration is the
/// normal case; the cap only bites for a `path` computed anew on many calls,
/// where the least recently used connection is closed to make room. A call
/// is self-contained (execScript commits or rolls back within it), so closing
/// an idle connection loses nothing.
const MAX_CONNS: usize = 32;

/// One declaration's resolved properties, read from every call.
struct DeclConfig {
    sql: SqlConfig,
    log: String,
}

impl DeclConfig {
    fn from_params(params: &Value) -> Self {
        let mut props = Map::new();
        if let Some(list) = params.pointer("/declaration/props").and_then(Value::as_array) {
            for p in list {
                if let Some(name) = p.get("name").and_then(Value::as_str) {
                    props.insert(name.to_string(), p.get("value").cloned().unwrap_or(Value::Null));
                }
            }
        }
        let gets = |k: &str| props.get(k).and_then(Value::as_str).unwrap_or("").to_string();
        DeclConfig {
            sql: SqlConfig {
                path: gets("path"),
                read_only: props.get("read_only").and_then(Value::as_bool).unwrap_or(true),
                max_rows: num_prop(props.get("max_rows")),
                busy_timeout_ms: num_prop(props.get("busy_timeout_ms")),
                statement_timeout_ms: num_prop(props.get("statement_timeout_ms")),
            },
            log: gets("log"),
        }
    }

    /// Identifies the connection these properties need: two declarations
    /// share one only when every property that shapes it is equal.
    fn conn_key(&self) -> String {
        let c = &self.sql;
        json!([
            c.path,
            c.read_only,
            c.max_rows,
            c.busy_timeout_ms,
            c.statement_timeout_ms
        ])
        .to_string()
    }
}

struct Conn {
    db: SqlDb,
    last_use: u64,
}

#[derive(Default)]
struct Server {
    conns: HashMap<String, Conn>,
    logs: HashMap<String, File>,
    calls: u64,
}

impl Server {
    fn handle_call(&mut self, params: &Value) -> Result<Value, String> {
        let cfg = DeclConfig::from_params(params);
        let decl = params
            .pointer("/declaration/name")
            .cloned()
            .unwrap_or(Value::Null);
        self.calls += 1;
        let seq = self.calls;
        let key = cfg.conn_key();
        self.open(&key, &cfg, &decl)?;

        let op = params.get("operation").and_then(Value::as_str).unwrap_or("");
        let (sql_text, args) = sql_and_args(params).map_err(|e| format!("sql-sqlite: {e}"))?;
        let conn = self.conns.get_mut(&key).expect("opened above");
        conn.last_use = seq;
        let db = &conn.db;

        let start = Instant::now();
        let res = match op {
            "query" => db.query(&sql_text, &args).map(Value::Array),
            "queryRow" => db
                .query_row(&sql_text, &args)
                .map(|r| r.map_or(Value::Null, Value::Object)),
            "queryValue" => db.query_value(&sql_text, &args),
            "exec" => db.exec(&sql_text, &args).map(Value::from),
            "execScript" => db.exec_script(&sql_text).map(Value::from),
            _ => Err(format!("sql-sqlite: unknown operation {op}")),
        };

        self.log_event(
            &cfg.log,
            json!({
                "ev": "call", "seq": seq, "decl": decl, "op": op,
                "sql_head": head(&sql_text), "nargs": args.len(),
                "dur_us": start.elapsed().as_micros() as u64, "err": res.is_err(),
            }),
        );
        res
    }

    /// Makes sure the connection for key is open, opening it from cfg when
    /// it is not. A failed open is not remembered: the next call tries again
    /// (the file may exist by then).
    fn open(&mut self, key: &str, cfg: &DeclConfig, decl: &Value) -> Result<(), String> {
        if self.conns.contains_key(key) {
            return Ok(());
        }
        if self.conns.len() >= MAX_CONNS
            && let Some(lru) = self
                .conns
                .iter()
                .min_by_key(|(_, c)| c.last_use)
                .map(|(k, _)| k.clone())
        {
            self.conns.remove(&lru);
        }
        let res = SqlDb::open(&cfg.sql);
        self.log_event(
            &cfg.log,
            json!({
                "ev": "init", "pid": std::process::id(), "decl": decl, "path": cfg.sql.path,
                "read_only": cfg.sql.read_only, "err": res.as_ref().err(),
            }),
        );
        self.conns.insert(
            key.to_string(),
            Conn {
                db: res?,
                last_use: 0,
            },
        );
        Ok(())
    }

    fn shutdown(&mut self, via: &str) {
        self.conns.clear();
        let paths: Vec<String> = self.logs.keys().cloned().collect();
        for p in paths {
            self.log_event(&p, json!({"ev": "shutdown", "calls": self.calls, "via": via}));
        }
    }

    /// Appends ev to the wire trace at path ("" = none), opening it once.
    fn log_event(&mut self, path: &str, mut ev: Value) {
        if path.is_empty() {
            return;
        }
        if !self.logs.contains_key(path) {
            let Ok(f) = OpenOptions::new().create(true).append(true).open(path) else {
                return;
            };
            self.logs.insert(path.to_string(), f);
        }
        let f = self.logs.get_mut(path).expect("inserted above");
        let t = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map_or(0, |d| d.as_nanos() as u64);
        ev["t"] = t.into();
        let _ = writeln!(f, "{ev}");
    }
}

/// Pulls the SQL text and the bind parameters out of a call: the `.mh` path
/// sends them positionally (sql first), and a `{sql, args}` named form is
/// accepted too.
fn sql_and_args(params: &Value) -> Result<(String, Vec<Value>), String> {
    if let Some(s) = params.pointer("/named_args/sql").and_then(Value::as_str) {
        let args = params
            .pointer("/named_args/args")
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default();
        return Ok((s.to_string(), args));
    }
    let args = params
        .get("args")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    let Some(first) = args.first() else {
        return Err("missing SQL text (first argument)".into());
    };
    let Some(s) = first.as_str() else {
        return Err("first argument must be the SQL string".into());
    };
    Ok((s.to_string(), args[1..].to_vec()))
}

fn head(sql: &str) -> String {
    sql.split_whitespace()
        .collect::<Vec<_>>()
        .join(" ")
        .chars()
        .take(80)
        .collect()
}

fn num_prop(v: Option<&Value>) -> u64 {
    match v {
        Some(Value::Number(n)) => n.as_f64().map_or(0, |f| f.max(0.0) as u64),
        Some(Value::String(s)) => s.trim().parse::<f64>().map_or(0, |f| f.max(0.0) as u64),
        _ => 0,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn positional_and_named_args() {
        let p = json!({"args": ["SELECT ?1", 7, "x"]});
        assert_eq!(
            sql_and_args(&p).unwrap(),
            ("SELECT ?1".to_string(), vec![json!(7), json!("x")])
        );

        let p = json!({"args": [], "named_args": {"sql": "SELECT 1", "args": [true]}});
        assert_eq!(
            sql_and_args(&p).unwrap(),
            ("SELECT 1".to_string(), vec![json!(true)])
        );

        assert!(sql_and_args(&json!({"args": []})).is_err());
        assert!(sql_and_args(&json!({"args": [1]})).is_err());
    }

    #[test]
    fn head_collapses_whitespace_and_truncates() {
        assert_eq!(head("SELECT\n   a,\tb  FROM t"), "SELECT a, b FROM t");
        assert_eq!(head(&"x".repeat(200)).len(), 80);
    }

    /// A `call` request for declaration name with the given props.
    fn call(name: &str, props: Value, op: &str, sql: &str) -> Value {
        let props: Vec<Value> = props
            .as_object()
            .unwrap()
            .iter()
            .map(|(k, v)| json!({"name": k, "value": v}))
            .collect();
        json!({
            "declaration": {"kind": "data", "name": name, "props": props},
            "operation": op,
            "args": [sql],
        })
    }

    fn path_in(dir: &tempfile::TempDir, file: &str) -> String {
        dir.path().join(file).to_string_lossy().into_owned()
    }

    /// The issue's reproduction: two declarations, two files.
    #[test]
    fn each_declaration_uses_its_own_file() {
        let dir = tempfile::tempdir().unwrap();
        let um = json!({"path": path_in(&dir, "um.db"), "read_only": false});
        let dois = json!({"path": path_in(&dir, "dois.db"), "read_only": false});
        let mut s = Server::default();
        s.handle_call(&call(
            "Um",
            um.clone(),
            "execScript",
            "CREATE TABLE IF NOT EXISTS t (x INTEGER); INSERT INTO t VALUES (1);",
        ))
        .unwrap();
        s.handle_call(&call(
            "Dois",
            dois.clone(),
            "execScript",
            "CREATE TABLE IF NOT EXISTS t (x INTEGER); INSERT INTO t VALUES (1); INSERT INTO t VALUES (2);",
        ))
        .unwrap();

        let count = |s: &mut Server, props: &Value| {
            s.handle_call(&call("X", props.clone(), "queryValue", "SELECT count(*) FROM t"))
                .unwrap()
        };
        assert_eq!(count(&mut s, &um), json!(1));
        assert_eq!(count(&mut s, &dois), json!(2));
        assert!(dir.path().join("dois.db").exists());
    }

    /// Same file, two modes: the read-only declaration still refuses writes.
    #[test]
    fn read_only_is_per_declaration() {
        let dir = tempfile::tempdir().unwrap();
        let db = path_in(&dir, "shared.db");
        let rw = json!({"path": db, "read_only": false});
        let ro = json!({"path": db, "read_only": true});
        let mut s = Server::default();
        s.handle_call(&call("Rw", rw.clone(), "exec", "CREATE TABLE t (x INTEGER)"))
            .unwrap();
        let err = s
            .handle_call(&call(
                "Ro",
                ro.clone(),
                "query",
                "INSERT INTO t VALUES (1) RETURNING x",
            ))
            .unwrap_err();
        assert!(
            err.to_lowercase().contains("readonly") || err.to_lowercase().contains("read-only"),
            "{err}"
        );
        assert!(
            s.handle_call(&call("Ro", ro, "exec", "INSERT INTO t VALUES (1)"))
                .is_err()
        );
        // The read-write one, opened first, is unaffected.
        s.handle_call(&call("Rw", rw, "exec", "INSERT INTO t VALUES (2)"))
            .unwrap();
    }

    /// A path that changes between calls opens the new file; nothing goes to
    /// the previous one.
    #[test]
    fn a_changed_path_never_writes_to_the_previous_one() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = Server::default();
        for (file, rows) in [("a.db", 1), ("b.db", 2)] {
            let props = json!({"path": path_in(&dir, file), "read_only": false});
            let mut script = "CREATE TABLE t (x INTEGER);".to_string();
            for i in 0..rows {
                script.push_str(&format!(" INSERT INTO t VALUES ({i});"));
            }
            s.handle_call(&call("Computed", props, "execScript", &script))
                .unwrap();
        }
        for (file, want) in [("a.db", 1), ("b.db", 2)] {
            let props = json!({"path": path_in(&dir, file)});
            let n = s
                .handle_call(&call("R", props, "queryValue", "SELECT count(*) FROM t"))
                .unwrap();
            assert_eq!(n, json!(want), "{file}");
        }
    }

    /// max_rows (like busy_timeout_ms) is the declaration's own.
    #[test]
    fn max_rows_is_per_declaration() {
        let dir = tempfile::tempdir().unwrap();
        let db = path_in(&dir, "rows.db");
        let mut s = Server::default();
        s.handle_call(&call(
            "W",
            json!({"path": db, "read_only": false}),
            "execScript",
            "CREATE TABLE t (x INTEGER); INSERT INTO t VALUES (1); INSERT INTO t VALUES (2);",
        ))
        .unwrap();
        let tight = json!({"path": db, "max_rows": 1});
        let loose = json!({"path": db, "max_rows": 10});
        assert!(
            s.handle_call(&call("Tight", tight, "query", "SELECT x FROM t"))
                .is_err()
        );
        let rows = s
            .handle_call(&call("Loose", loose, "query", "SELECT x FROM t"))
            .unwrap();
        assert_eq!(rows.as_array().unwrap().len(), 2);
    }

    /// Past MAX_CONNS the least recently used connection is closed, and a
    /// later call to it reopens it transparently.
    #[test]
    fn connections_are_capped() {
        let dir = tempfile::tempdir().unwrap();
        let mut s = Server::default();
        let props = |i: usize| json!({"path": path_in(&dir, &format!("{i}.db")), "read_only": false});
        for i in 0..=MAX_CONNS {
            s.handle_call(&call(
                "D",
                props(i),
                "exec",
                "CREATE TABLE IF NOT EXISTS t (x INTEGER)",
            ))
            .unwrap();
        }
        assert_eq!(s.conns.len(), MAX_CONNS);
        s.handle_call(&call("D", props(0), "exec", "INSERT INTO t VALUES (1)"))
            .unwrap();
        assert_eq!(s.conns.len(), MAX_CONNS);
    }

    #[test]
    fn numeric_props() {
        assert_eq!(num_prop(Some(&json!(250))), 250);
        assert_eq!(num_prop(Some(&json!("1500"))), 1500);
        assert_eq!(num_prop(Some(&json!(-3))), 0);
        assert_eq!(num_prop(None), 0);
    }
}
