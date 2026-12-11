//! mhl-rag-sqlite-vec is an official `rag`-kind mhl extension: a vector store
//! for retrieval-augmented generation in a local SQLite file, searched with
//! sqlite-vec. A workflow keeps text chunks with their embeddings and
//! metadata, then asks for the k nearest to a query embedding.
//!
//! ```mhl
//! extension rag Docs {
//!     path:       "data/docs.db"
//!     dimensions: 768
//!     filterable: { source: "text" }
//! }
//!
//! pipeline Ask {
//!     step retrieve {
//!         var hits = Docs.search(queryVector, k: 4, filter: { source: "handbook.md" })
//!         log(hits)   // [{"id":"handbook.md#3","distance":0.12,"text":"…","metadata":{…}}, …]
//!     }
//! }
//! ```
//!
//! The package stores and searches embeddings; it does not compute them —
//! the workflow does, with whatever embedding model it uses.
//!
//! Methods: upsert(id, embedding, text?, metadata?) -> bool · upsertMany(items)
//! -> number · search(embedding, k?, filter?, max_distance?) -> [object] ·
//! get(id) -> object|null · delete(id) -> bool · deleteWhere(filter) -> number
//! · count(filter?) -> number · info() -> object. Each argument may be passed by
//! position or by name.
//!
//! Wire contract: newline-delimited JSON-RPC on stdin/stdout (`initialize`,
//! `call`, `shutdown`). Calls are handled in arrival order — SQLite serializes
//! writers anyway, and responses are matched by id.
//!
//! The runtime runs one sidecar per package for every declaration of its
//! kind, and sends each call the declaration's resolved properties. Each
//! distinct set of store properties gets its own connection, so two
//! declarations never share a collection or a mode, and a `path` computed anew
//! is honoured on the call that computes it.

mod store;

use std::collections::HashMap;
use std::fs::{File, OpenOptions};
use std::io::{self, BufRead, Write};
use std::time::{Instant, SystemTime, UNIX_EPOCH};

use serde_json::{Map, Value, json};

use store::{MAX_K, Store, StoreConfig, json_type, whole};

const EXT_ID: &str = "mhl.rag.sqlite-vec";
const EXT_VERSION: &str = env!("CARGO_PKG_VERSION");
const API_VERSION: &str = "1";

/// Default k of a `search` that names none.
const DEFAULT_K: u64 = 5;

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
/// where the least recently used connection is closed to make room. Every
/// call commits within itself, so closing an idle connection loses nothing.
const MAX_CONNS: usize = 32;

/// One declaration's resolved properties, read from every call.
struct DeclConfig {
    store: StoreConfig,
    /// The properties that shape the connection, as given: its cache key.
    key: String,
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
        let get = |k: &str| props.get(k).filter(|v| !v.is_null()).cloned();
        let gets = |k: &str| props.get(k).and_then(Value::as_str).map(str::to_string);
        let store = StoreConfig {
            path: gets("path").unwrap_or_default(),
            collection: gets("collection"),
            dimensions: get("dimensions"),
            metric: gets("metric"),
            filterable: get("filterable"),
            // A vector store exists to be written: read-write unless asked.
            read_only: props.get("read_only").and_then(Value::as_bool).unwrap_or(false),
            busy_timeout_ms: num_prop(props.get("busy_timeout_ms")),
        };
        let key = json!([
            store.path,
            store.collection,
            store.dimensions,
            store.metric,
            store.filterable,
            store.read_only,
            store.busy_timeout_ms,
        ])
        .to_string();
        DeclConfig {
            store,
            key,
            log: gets("log").unwrap_or_default(),
        }
    }
}

struct Conn {
    store: Store,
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
        self.open(&cfg, &decl)
            .map_err(|e| format!("rag-sqlite-vec: {e}"))?;

        let op = params.get("operation").and_then(Value::as_str).unwrap_or("");
        let conn = self.conns.get_mut(&cfg.key).expect("opened above");
        conn.last_use = seq;

        let start = Instant::now();
        let res = dispatch(&conn.store, op, params).map_err(|e| format!("rag-sqlite-vec: {op}: {e}"));
        self.log_event(
            &cfg.log,
            json!({
                "ev": "call", "seq": seq, "decl": decl, "op": op,
                "rows": res.as_ref().ok().and_then(Value::as_array).map(Vec::len),
                "dur_us": start.elapsed().as_micros() as u64, "err": res.is_err(),
            }),
        );
        res
    }

    /// Makes sure the connection for cfg is open, opening it when it is not.
    /// A failed open is not remembered: the next call tries again (the file
    /// or the collection may exist by then).
    fn open(&mut self, cfg: &DeclConfig, decl: &Value) -> Result<(), String> {
        if self.conns.contains_key(&cfg.key) {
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
        let res = Store::open(&cfg.store);
        self.log_event(
            &cfg.log,
            json!({
                "ev": "init", "pid": std::process::id(), "decl": decl, "path": cfg.store.path,
                "collection": cfg.store.collection, "read_only": cfg.store.read_only,
                "err": res.as_ref().err(),
            }),
        );
        self.conns.insert(
            cfg.key.clone(),
            Conn {
                store: res?,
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

    /// Appends ev to the wire trace at path ("" = none), opening it once. A
    /// trace names operations and counts, never ids, text or vectors.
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

/// Runs one operation on the store.
fn dispatch(store: &Store, op: &str, params: &Value) -> Result<Value, String> {
    match op {
        "upsert" => {
            let a = Args::new(params, &["id", "embedding", "text", "metadata"])?;
            let chunk = store.chunk(
                "",
                a.get("id"),
                a.get("embedding"),
                a.get("text"),
                a.get("metadata"),
            )?;
            store.upsert(&chunk).map(Value::from)
        }
        "upsertMany" => {
            let a = Args::new(params, &["items"])?;
            let items = match a.get("items") {
                Some(Value::Array(items)) => items,
                None => return Err("items: required — a list of {id, embedding, text?, metadata?}".into()),
                Some(v) => return Err(format!("items: expected a list, got {}", json_type(v))),
            };
            // Every item is checked before anything is written.
            let mut chunks = Vec::with_capacity(items.len());
            for (i, item) in items.iter().enumerate() {
                let at = format!("items[{i}].");
                let Value::Object(m) = item else {
                    return Err(format!("items[{i}]: expected an object, got {}", json_type(item)));
                };
                if let Some(k) = m
                    .keys()
                    .find(|k| !matches!(k.as_str(), "id" | "embedding" | "text" | "metadata"))
                {
                    return Err(format!("{at}{k}: unknown field (id, embedding, text, metadata)"));
                }
                let field = |k: &str| m.get(k).filter(|v| !v.is_null());
                chunks.push(store.chunk(
                    &at,
                    field("id"),
                    field("embedding"),
                    field("text"),
                    field("metadata"),
                )?);
            }
            store.upsert_many(&chunks).map(Value::from)
        }
        "search" => {
            let a = Args::new(params, &["embedding", "k", "filter", "max_distance"])?;
            let query = store.vector(a.get("embedding"), "embedding")?;
            let k = match a.get("k") {
                None => DEFAULT_K,
                Some(v) => whole(v)
                    .filter(|&k| (1..=MAX_K as i64).contains(&k))
                    .ok_or_else(|| format!("k: expected a whole number from 1 to {MAX_K}, got {v}"))?
                    as u64,
            };
            let filter = store.filter(a.get("filter"))?;
            let max_distance = match a.get("max_distance") {
                None => None,
                Some(v) => Some(
                    v.as_f64()
                        .filter(|d| *d >= 0.0)
                        .ok_or_else(|| format!("max_distance: expected a number >= 0, got {v}"))?,
                ),
            };
            store.search(query, k, &filter, max_distance).map(Value::Array)
        }
        "get" => {
            let a = Args::new(params, &["id"])?;
            store.get(&a.id()?).map(|r| r.unwrap_or(Value::Null))
        }
        "delete" => {
            let a = Args::new(params, &["id"])?;
            store.delete(&a.id()?).map(Value::from)
        }
        "deleteWhere" => {
            let a = Args::new(params, &["filter"])?;
            let filter = store.filter(a.get("filter"))?;
            store.delete_where(&filter).map(Value::from)
        }
        "count" => {
            let a = Args::new(params, &["filter"])?;
            let filter = store.filter(a.get("filter"))?;
            store.count(&filter).map(Value::from)
        }
        "info" => {
            Args::new(params, &[])?;
            store.info()
        }
        _ => Err(
            "unknown operation (upsert, upsertMany, search, get, delete, deleteWhere, count, info)".into(),
        ),
    }
}

/// A call's arguments, each read by name first, then by position: `.mh` sends
/// `Docs.search(v, k: 3)` as args [v] plus named_args {k: 3}. A null counts as
/// absent, so a later positional argument can follow a skipped one.
struct Args<'a> {
    names: &'a [&'a str],
    positional: Vec<Value>,
    named: Map<String, Value>,
}

impl<'a> Args<'a> {
    fn new(params: &Value, names: &'a [&'a str]) -> Result<Self, String> {
        let positional = params
            .get("args")
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default();
        let named = params
            .get("named_args")
            .and_then(Value::as_object)
            .cloned()
            .unwrap_or_default();
        let takes = || {
            if names.is_empty() {
                "it takes none".to_string()
            } else {
                format!("it takes {}", names.join(", "))
            }
        };
        if positional.len() > names.len() {
            return Err(format!("{} arguments given; {}", positional.len(), takes()));
        }
        for k in named.keys() {
            match names.iter().position(|n| n == k) {
                None => return Err(format!("unknown argument {k:?}; {}", takes())),
                Some(i) if i < positional.len() => {
                    return Err(format!("argument {k:?} given both by position and by name"));
                }
                Some(_) => {}
            }
        }
        Ok(Args {
            names,
            positional,
            named,
        })
    }

    fn get(&self, name: &str) -> Option<&Value> {
        let i = self.names.iter().position(|n| *n == name)?;
        self.named
            .get(name)
            .or_else(|| self.positional.get(i))
            .filter(|v| !v.is_null())
    }

    fn id(&self) -> Result<String, String> {
        match self.get("id") {
            Some(Value::String(s)) if !s.is_empty() => Ok(s.clone()),
            Some(Value::String(_)) => Err("id: must not be empty".into()),
            None => Err("id: required".into()),
            Some(v) => Err(format!("id: expected a string, got {}", json_type(v))),
        }
    }
}

fn num_prop(v: Option<&Value>) -> u64 {
    match v {
        Some(Value::Number(n)) => n.as_f64().map_or(0, |f| f.max(0.0) as u64),
        Some(Value::String(s)) => s.trim().parse::<f64>().map_or(0, |f| f.max(0.0) as u64),
        _ => 0,
    }
}

#[cfg(test)]
mod tests;
