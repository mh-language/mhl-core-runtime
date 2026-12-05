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
//! `call`, `shutdown`). Calls are handled in arrival order on one connection —
//! SQLite serializes writers anyway, and responses are matched by id.

mod sql;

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
            Some("call") => {
                s.config(&params);
                match s.handle_call(&params) {
                    Ok(result) => json!({"id": id, "result": result}),
                    Err(message) => json!({"id": id, "error": {"message": message}}),
                }
            }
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

#[derive(Default)]
struct Server {
    configured: bool,
    db: Option<SqlDb>,
    cfg_err: Option<String>,
    log: Option<File>,
    calls: u64,
}

impl Server {
    fn handle_call(&mut self, params: &Value) -> Result<Value, String> {
        if let Some(e) = &self.cfg_err {
            return Err(e.clone());
        }
        let op = params.get("operation").and_then(Value::as_str).unwrap_or("");
        let (sql_text, args) = sql_and_args(params).map_err(|e| format!("sql-sqlite: {e}"))?;
        let db = self.db.as_ref().expect("configured without error");

        self.calls += 1;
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

        let decl = params
            .pointer("/declaration/name")
            .cloned()
            .unwrap_or(Value::Null);
        self.log_event(json!({
            "ev": "call", "seq": self.calls, "decl": decl, "op": op,
            "sql_head": head(&sql_text), "nargs": args.len(),
            "dur_us": start.elapsed().as_micros() as u64, "err": res.is_err(),
        }));
        res
    }

    /// Reads the declaration's props on the first call; later calls reuse the
    /// connection (the runtime sends the same declaration every time).
    fn config(&mut self, params: &Value) {
        if self.configured {
            return;
        }
        self.configured = true;

        let mut props = Map::new();
        if let Some(list) = params.pointer("/declaration/props").and_then(Value::as_array) {
            for p in list {
                if let Some(name) = p.get("name").and_then(Value::as_str) {
                    props.insert(name.to_string(), p.get("value").cloned().unwrap_or(Value::Null));
                }
            }
        }
        let gets = |k: &str| props.get(k).and_then(Value::as_str).unwrap_or("").to_string();

        let log_path = gets("log");
        if !log_path.is_empty() {
            self.log = OpenOptions::new().create(true).append(true).open(log_path).ok();
        }

        let cfg = SqlConfig {
            path: gets("path"),
            read_only: props.get("read_only").and_then(Value::as_bool).unwrap_or(true),
            max_rows: num_prop(props.get("max_rows")),
            busy_timeout_ms: num_prop(props.get("busy_timeout_ms")),
            statement_timeout_ms: num_prop(props.get("statement_timeout_ms")),
        };
        match SqlDb::open(&cfg) {
            Ok(db) => self.db = Some(db),
            Err(e) => self.cfg_err = Some(e),
        }
        self.log_event(json!({
            "ev": "init", "pid": std::process::id(), "path": cfg.path,
            "read_only": cfg.read_only, "err": self.cfg_err,
        }));
    }

    fn shutdown(&mut self, via: &str) {
        self.db = None;
        self.log_event(json!({"ev": "shutdown", "calls": self.calls, "via": via}));
    }

    fn log_event(&mut self, mut ev: Value) {
        let Some(f) = self.log.as_mut() else { return };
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

    #[test]
    fn numeric_props() {
        assert_eq!(num_prop(Some(&json!(250))), 250);
        assert_eq!(num_prop(Some(&json!("1500"))), 1500);
        assert_eq!(num_prop(Some(&json!(-3))), 0);
        assert_eq!(num_prop(None), 0);
    }
}
