//! Store keeps one RAG collection in a SQLite file: a sqlite-vec `vec0`
//! virtual table of chunks, each an id, an embedding, its text and its
//! metadata, searched by k-nearest-neighbour distance.
//!
//! A collection's shape — `dimensions`, `metric` and the `filterable`
//! metadata columns — is fixed when the table is created, so it is recorded in
//! a `mhl_rag_collections` table beside it. A later declaration may leave any
//! of them out (it adopts the recorded value) but never contradict one.
//!
//! The vec0 table is
//!
//! ```sql
//! CREATE VIRTUAL TABLE chunks USING vec0(
//!     id text primary key,
//!     embedding float[768] distance_metric=cosine,
//!     source text, year integer,      -- one column per filterable key
//!     +text text,                     -- auxiliary: returned, never filtered
//!     +metadata text                  -- the whole metadata object, as JSON
//! )
//! ```
//!
//! A filterable key is copied out of each chunk's metadata into its own
//! column, which is what lets a `search` filter *before* the k nearest are
//! picked (sqlite-vec's metadata columns), so a filter never shrinks the
//! result below k when k matches exist. Those columns cannot hold NULL, so a
//! chunk must carry every filterable key.

use std::fs;
use std::path::Path;
use std::sync::Once;
use std::time::Duration;

use rusqlite::types::Value as SqlValue;
use rusqlite::{
    Connection, OpenFlags, OptionalExtension, Transaction, TransactionBehavior, params, params_from_iter,
};
use serde_json::{Map, Value, json};

/// The largest k sqlite-vec accepts in a KNN query.
pub const MAX_K: u64 = 4096;
/// sqlite-vec allows at most 16 metadata columns on a vec0 table.
const MAX_FILTERABLE: usize = 16;
pub const DEFAULT_COLLECTION: &str = "chunks";
const DEFAULT_BUSY_TIMEOUT_MS: u64 = 5_000;
/// Where each collection's shape is recorded.
const META_TABLE: &str = "mhl_rag_collections";
/// Columns of every collection, and names a filter cannot take.
const RESERVED: [&str; 7] = ["id", "embedding", "text", "metadata", "distance", "k", "rowid"];

/// Registers sqlite-vec with every connection this process opens from now on.
fn register_vec() {
    static ONCE: Once = Once::new();
    ONCE.call_once(|| {
        // SAFETY: sqlite3_vec_init has the sqlite3 extension entry-point
        // signature (db, pzErrMsg, pApi) -> c_int; the crate declares it
        // without arguments, so it is cast through a raw pointer, exactly as
        // sqlite-vec documents for Rust.
        unsafe {
            #[allow(clippy::missing_transmute_annotations)]
            rusqlite::ffi::sqlite3_auto_extension(Some(std::mem::transmute(
                sqlite_vec::sqlite3_vec_init as *const (),
            )));
        }
    });
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Metric {
    Cosine,
    L2,
    L1,
}

impl Metric {
    fn parse(s: &str) -> Result<Self, String> {
        match s.trim().to_ascii_lowercase().as_str() {
            "cosine" => Ok(Metric::Cosine),
            "l2" => Ok(Metric::L2),
            "l1" => Ok(Metric::L1),
            other => Err(format!("metric {other:?} is not one of cosine, l2, l1")),
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            Metric::Cosine => "cosine",
            Metric::L2 => "l2",
            Metric::L1 => "l1",
        }
    }
}

/// The type of a filterable metadata column (a vec0 metadata column).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ColType {
    Text,
    Integer,
    Float,
    Boolean,
}

impl ColType {
    /// sqlite-vec's names, plus mhl's own (`string`, `number`, `bool`).
    fn parse(s: &str) -> Option<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "text" | "string" => Some(ColType::Text),
            "integer" => Some(ColType::Integer),
            "float" | "number" => Some(ColType::Float),
            "boolean" | "bool" => Some(ColType::Boolean),
            _ => None,
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            ColType::Text => "text",
            ColType::Integer => "integer",
            ColType::Float => "float",
            ColType::Boolean => "boolean",
        }
    }
}

/// A collection's fixed shape.
#[derive(Clone, Debug, PartialEq)]
pub struct Schema {
    pub dimensions: usize,
    pub metric: Metric,
    /// Filterable metadata columns, in declared order.
    pub filterable: Vec<(String, ColType)>,
}

impl Schema {
    fn col(&self, name: &str) -> Option<ColType> {
        self.filterable.iter().find(|(n, _)| n == name).map(|(_, t)| *t)
    }

    /// The filterable columns as `{name: type}`, sorted by name: the form
    /// recorded in the metadata table and compared against a declaration.
    fn filterable_json(&self) -> Value {
        let mut cols: Vec<_> = self.filterable.iter().collect();
        cols.sort_by(|a, b| a.0.cmp(&b.0));
        Value::Object(
            cols.into_iter()
                .map(|(n, t)| (n.clone(), t.as_str().into()))
                .collect(),
        )
    }

    fn create_sql(&self, name: &str) -> String {
        let mut cols = vec![
            "id text primary key".to_string(),
            format!(
                "embedding float[{}] distance_metric={}",
                self.dimensions,
                self.metric.as_str()
            ),
        ];
        cols.extend(self.filterable.iter().map(|(n, t)| format!("{n} {}", t.as_str())));
        cols.push("+text text".into());
        cols.push("+metadata text".into());
        format!("CREATE VIRTUAL TABLE \"{name}\" USING vec0({})", cols.join(", "))
    }
}

/// A declaration's properties, as the runtime resolved them.
#[derive(Default)]
pub struct StoreConfig {
    pub path: String,
    pub collection: Option<String>,
    pub dimensions: Option<Value>,
    pub metric: Option<String>,
    pub filterable: Option<Value>,
    pub read_only: bool,
    pub busy_timeout_ms: u64,
}

/// What a declaration says about the shape; None = adopt the recorded one.
struct Declared {
    dimensions: Option<usize>,
    metric: Option<Metric>,
    filterable: Option<Vec<(String, ColType)>>,
}

impl Declared {
    fn parse(cfg: &StoreConfig) -> Result<Self, String> {
        let dimensions = match &cfg.dimensions {
            None | Some(Value::Null) => None,
            Some(v) => Some(
                whole(v)
                    .filter(|&n| n > 0 && n <= 8192)
                    .ok_or_else(|| format!("dimensions must be a whole number from 1 to 8192, got {v}"))?
                    as usize,
            ),
        };
        let metric = match cfg.metric.as_deref().map(str::trim) {
            None | Some("") => None,
            Some(s) => Some(Metric::parse(s)?),
        };
        let filterable = match &cfg.filterable {
            None | Some(Value::Null) => None,
            Some(Value::Object(m)) => Some(filterable_columns(m)?),
            Some(v) => {
                return Err(format!(
                    "filterable must be an object of column types, e.g. {{ source: \"text\" }}, got {v}"
                ));
            }
        };
        Ok(Declared {
            dimensions,
            metric,
            filterable,
        })
    }

    /// The schema to create a collection with: dimensions is required.
    fn for_create(&self, name: &str) -> Result<Schema, String> {
        let dimensions = self.dimensions.ok_or_else(|| {
            format!("collection {name:?} does not exist yet: `dimensions` is required to create it")
        })?;
        Ok(Schema {
            dimensions,
            metric: self.metric.unwrap_or(Metric::Cosine),
            filterable: self.filterable.clone().unwrap_or_default(),
        })
    }

    /// Fails when the declaration contradicts the recorded shape.
    fn check(&self, stored: &Schema, name: &str) -> Result<(), String> {
        let mismatch = |what: &str, declared: String, recorded: String| {
            format!(
                "collection {name:?} was created with {what} {recorded}, the declaration says {declared} — \
                 a collection's shape is fixed: use another collection (or path), or drop the {what} property"
            )
        };
        if let Some(d) = self.dimensions
            && d != stored.dimensions
        {
            return Err(mismatch(
                "dimensions",
                d.to_string(),
                stored.dimensions.to_string(),
            ));
        }
        if let Some(m) = self.metric
            && m != stored.metric
        {
            return Err(mismatch(
                "metric",
                m.as_str().into(),
                stored.metric.as_str().into(),
            ));
        }
        if let Some(f) = &self.filterable {
            let declared = Schema {
                filterable: f.clone(),
                ..stored.clone()
            }
            .filterable_json();
            let recorded = stored.filterable_json();
            if declared != recorded {
                return Err(mismatch("filterable", declared.to_string(), recorded.to_string()));
            }
        }
        Ok(())
    }
}

/// Validates a `filterable` object into (column, type) pairs.
fn filterable_columns(m: &Map<String, Value>) -> Result<Vec<(String, ColType)>, String> {
    if m.len() > MAX_FILTERABLE {
        return Err(format!(
            "filterable declares {} columns; sqlite-vec allows at most {MAX_FILTERABLE}",
            m.len()
        ));
    }
    let mut out: Vec<(String, ColType)> = Vec::with_capacity(m.len());
    for (name, ty) in m {
        if !is_ident(name) {
            return Err(format!(
                "filterable: {name:?} is not a column name (letters, digits and _, not starting with a digit)"
            ));
        }
        if RESERVED.iter().any(|r| r.eq_ignore_ascii_case(name)) {
            return Err(format!(
                "filterable: {name:?} is reserved ({})",
                RESERVED.join(", ")
            ));
        }
        if out.iter().any(|(n, _)| n.eq_ignore_ascii_case(name)) {
            return Err(format!(
                "filterable: {name:?} is declared twice (column names ignore case)"
            ));
        }
        let t = ty.as_str().and_then(ColType::parse).ok_or_else(|| {
            format!("filterable.{name}: {ty} is not a column type (text, integer, float, boolean)")
        })?;
        out.push((name.clone(), t));
    }
    Ok(out)
}

fn is_ident(s: &str) -> bool {
    let mut chars = s.chars();
    chars.next().is_some_and(|c| c.is_ascii_alphabetic() || c == '_')
        && chars.all(|c| c.is_ascii_alphanumeric() || c == '_')
        && s.len() <= 64
}

fn collection_name(given: Option<&str>) -> Result<String, String> {
    let name = given
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(DEFAULT_COLLECTION);
    if !is_ident(name) || name.starts_with('_') {
        return Err(format!(
            "collection {name:?} is not a table name (a letter, then letters, digits and _; at most 64)"
        ));
    }
    let lower = name.to_ascii_lowercase();
    if lower.starts_with("sqlite_") || lower == META_TABLE {
        return Err(format!("collection {name:?} is a reserved table name"));
    }
    Ok(name.to_string())
}

/// One chunk, validated against the collection's schema and ready to write.
pub struct Chunk {
    id: String,
    embedding: Vec<u8>,
    text: Option<String>,
    metadata: String,
    /// The filterable columns' values, in schema order.
    cols: Vec<SqlValue>,
}

/// A compiled `filter`: SQL conditions joined by AND, and their bound values.
#[derive(Default)]
pub struct Filter {
    conds: Vec<String>,
    values: Vec<SqlValue>,
}

impl Filter {
    fn is_empty(&self) -> bool {
        self.conds.is_empty()
    }

    fn and_clause(&self) -> String {
        self.conds.iter().map(|c| format!(" AND {c}")).collect()
    }
}

pub struct Store {
    conn: Connection,
    name: String,
    schema: Schema,
    read_only: bool,
}

impl Store {
    pub fn open(cfg: &StoreConfig) -> Result<Self, String> {
        register_vec();
        let path = cfg.path.trim();
        if path.is_empty() {
            return Err(err("`path` is required"));
        }
        let name = collection_name(cfg.collection.as_deref()).map_err(|e| err(&e))?;
        let declared = Declared::parse(cfg).map_err(|e| err(&e))?;

        let flags = if cfg.read_only {
            OpenFlags::SQLITE_OPEN_READ_ONLY | OpenFlags::SQLITE_OPEN_NO_MUTEX
        } else {
            if let Some(dir) = Path::new(path).parent().filter(|d| !d.as_os_str().is_empty()) {
                fs::create_dir_all(dir).map_err(|e| err(&format!("create {}: {e}", dir.display())))?;
            }
            OpenFlags::SQLITE_OPEN_READ_WRITE
                | OpenFlags::SQLITE_OPEN_CREATE
                | OpenFlags::SQLITE_OPEN_NO_MUTEX
        };
        let conn = Connection::open_with_flags(path, flags).map_err(|e| err(&format!("open {path}: {e}")))?;
        let busy = if cfg.busy_timeout_ms > 0 {
            cfg.busy_timeout_ms
        } else {
            DEFAULT_BUSY_TIMEOUT_MS
        };
        conn.busy_timeout(Duration::from_millis(busy)).map_err(wrap)?;
        if cfg.read_only {
            conn.pragma_update(None, "query_only", true).map_err(wrap)?;
        }
        // Fail at init, not on the first call, when the file is not a database.
        conn.query_row("SELECT count(*) FROM sqlite_schema", [], |_| Ok(()))
            .map_err(|e| err(&format!("open {path}: {e}")))?;

        let schema = ensure_collection(&conn, &name, &declared, cfg.read_only, path).map_err(|e| err(&e))?;
        Ok(Store {
            conn,
            name,
            schema,
            read_only: cfg.read_only,
        })
    }

    /// Validates one chunk. `at` prefixes error paths ("items[3].").
    pub fn chunk(
        &self,
        at: &str,
        id: Option<&Value>,
        embedding: Option<&Value>,
        text: Option<&Value>,
        metadata: Option<&Value>,
    ) -> Result<Chunk, String> {
        let id = match id {
            Some(Value::String(s)) if !s.is_empty() => s.clone(),
            Some(Value::String(_)) => return Err(format!("{at}id: must not be empty")),
            None => return Err(format!("{at}id: required")),
            Some(v) => return Err(format!("{at}id: expected a string, got {}", json_type(v))),
        };
        let embedding = self.vector(embedding, &format!("{at}embedding"))?;
        let text = match text {
            None => None,
            Some(Value::String(s)) => Some(s.clone()),
            Some(v) => return Err(format!("{at}text: expected a string, got {}", json_type(v))),
        };
        let empty = Map::new();
        let meta = match metadata {
            None => &empty,
            Some(Value::Object(m)) => m,
            Some(v) => return Err(format!("{at}metadata: expected an object, got {}", json_type(v))),
        };
        let mut cols = Vec::with_capacity(self.schema.filterable.len());
        for (name, ty) in &self.schema.filterable {
            let what = format!("{at}metadata.{name}");
            match meta.get(name) {
                None | Some(Value::Null) => {
                    return Err(format!(
                        "{what}: required — {name} is a filterable {} column of collection {:?}, \
                         and sqlite-vec metadata columns cannot be NULL",
                        ty.as_str(),
                        self.name
                    ));
                }
                Some(v) => cols.push(typed(*ty, v, &what)?),
            }
        }
        Ok(Chunk {
            id,
            embedding,
            text,
            metadata: Value::Object(meta.clone()).to_string(),
            cols,
        })
    }

    /// Encodes an embedding as sqlite-vec's float32 BLOB, checking its length
    /// against the collection's dimensions.
    pub fn vector(&self, v: Option<&Value>, what: &str) -> Result<Vec<u8>, String> {
        let dims = self.schema.dimensions;
        let items = match v {
            Some(Value::Array(items)) => items,
            None => return Err(format!("{what}: required — an array of {dims} numbers")),
            Some(v) => {
                return Err(format!(
                    "{what}: expected an array of {dims} numbers, got {}",
                    json_type(v)
                ));
            }
        };
        if items.len() != dims {
            return Err(format!(
                "{what}: expected {dims} numbers (the collection's dimensions), got {}",
                items.len()
            ));
        }
        let mut out = Vec::with_capacity(dims * 4);
        let mut zero = true;
        for (i, x) in items.iter().enumerate() {
            let f = x
                .as_f64()
                .ok_or_else(|| format!("{what}[{i}]: expected a number, got {}", json_type(x)))?
                as f32;
            if !f.is_finite() {
                return Err(format!("{what}[{i}]: {x} is not a finite 32-bit float"));
            }
            zero &= f == 0.0;
            out.extend_from_slice(&f.to_le_bytes());
        }
        if zero && self.schema.metric == Metric::Cosine {
            return Err(format!("{what}: a zero vector has no cosine distance"));
        }
        Ok(out)
    }

    /// Compiles a `filter` object against the filterable columns:
    ///
    ///   { source: "a.md" }                 equality
    ///   { lang: ["pt", "en"] }             one of (same as { in: [...] })
    ///   { year: { gte: 2020, lt: 2025 } }  eq ne gt gte lt lte in (a `$` prefix is accepted)
    ///
    /// Keys are ANDed. A boolean column takes eq/ne only.
    pub fn filter(&self, v: Option<&Value>) -> Result<Filter, String> {
        let mut f = Filter::default();
        let m = match v {
            None => return Ok(f),
            Some(Value::Object(m)) => m,
            Some(v) => return Err(format!("filter: expected an object, got {}", json_type(v))),
        };
        for (key, cond) in m {
            let Some(ty) = self.schema.col(key) else {
                let cols: Vec<&str> = self.schema.filterable.iter().map(|(n, _)| n.as_str()).collect();
                return Err(format!(
                    "filter.{key}: not a filterable column of collection {:?} ({}) — \
                     filterable columns are fixed when the collection is created",
                    self.name,
                    if cols.is_empty() {
                        "it has none".to_string()
                    } else {
                        format!("it has: {}", cols.join(", "))
                    }
                ));
            };
            let col = format!("\"{key}\"");
            match cond {
                Value::Object(ops) => {
                    if ops.is_empty() {
                        return Err(format!("filter.{key}: an empty condition"));
                    }
                    for (op, arg) in ops {
                        let what = format!("filter.{key}.{op}");
                        let sql_op = match op.trim_start_matches('$') {
                            "eq" => "=",
                            "ne" => "!=",
                            "gt" => ">",
                            "gte" => ">=",
                            "lt" => "<",
                            "lte" => "<=",
                            "in" => {
                                f.push_in(&col, ty, arg, &what)?;
                                continue;
                            }
                            _ => {
                                return Err(format!(
                                    "{what}: unknown operator (eq, ne, gt, gte, lt, lte, in)"
                                ));
                            }
                        };
                        if ty == ColType::Boolean && !matches!(sql_op, "=" | "!=") {
                            return Err(format!("{what}: a boolean column takes only eq and ne"));
                        }
                        f.conds.push(format!("{col} {sql_op} ?"));
                        f.values.push(typed(ty, arg, &what)?);
                    }
                }
                Value::Array(_) => f.push_in(&col, ty, cond, &format!("filter.{key}"))?,
                scalar => {
                    f.conds.push(format!("{col} = ?"));
                    f.values.push(typed(ty, scalar, &format!("filter.{key}"))?);
                }
            }
        }
        Ok(f)
    }

    /// Inserts or replaces one chunk; true when its id was new.
    pub fn upsert(&self, chunk: &Chunk) -> Result<bool, String> {
        self.writable("upsert")?;
        let tx = Transaction::new_unchecked(&self.conn, TransactionBehavior::Immediate).map_err(wrap)?;
        let inserted = self.write(&tx, chunk)?;
        tx.commit().map_err(wrap)?;
        Ok(inserted)
    }

    /// Writes every chunk in one transaction (all or none); returns how many
    /// ids were new.
    pub fn upsert_many(&self, chunks: &[Chunk]) -> Result<u64, String> {
        self.writable("upsertMany")?;
        let tx = Transaction::new_unchecked(&self.conn, TransactionBehavior::Immediate).map_err(wrap)?;
        let mut inserted = 0;
        for (i, c) in chunks.iter().enumerate() {
            if self.write(&tx, c).map_err(|e| format!("items[{i}]: {e}"))? {
                inserted += 1;
            }
        }
        tx.commit().map_err(wrap)?;
        Ok(inserted)
    }

    /// UPDATE the row in place when the id exists (sqlite-vec 0.1.9 has no
    /// INSERT OR REPLACE on vec0), else INSERT it.
    fn write(&self, tx: &Transaction<'_>, c: &Chunk) -> Result<bool, String> {
        let names: Vec<String> = self
            .schema
            .filterable
            .iter()
            .map(|(n, _)| format!("\"{n}\""))
            .collect();
        let mut values: Vec<SqlValue> = vec![
            SqlValue::Blob(c.embedding.clone()),
            c.text.clone().map_or(SqlValue::Null, SqlValue::Text),
            SqlValue::Text(c.metadata.clone()),
        ];
        values.extend(c.cols.iter().cloned());

        let sets: String = names.iter().map(|n| format!(", {n} = ?")).collect();
        let update = format!(
            "UPDATE \"{}\" SET embedding = ?, text = ?, metadata = ?{sets} WHERE id = ?",
            self.name
        );
        let mut with_id = values.clone();
        with_id.push(SqlValue::Text(c.id.clone()));
        if tx.execute(&update, params_from_iter(with_id)).map_err(wrap)? > 0 {
            return Ok(false);
        }

        let cols: String = names.iter().map(|n| format!(", {n}")).collect();
        let marks: String = names.iter().map(|_| ", ?").collect();
        let insert = format!(
            "INSERT INTO \"{}\" (id, embedding, text, metadata{cols}) VALUES (?, ?, ?, ?{marks})",
            self.name
        );
        let mut row = vec![SqlValue::Text(c.id.clone())];
        row.extend(values);
        tx.execute(&insert, params_from_iter(row)).map_err(wrap)?;
        Ok(true)
    }

    /// The k chunks nearest to the query embedding that pass the filter,
    /// nearest first: `[{id, distance, text, metadata}]`. With max_distance,
    /// farther ones are dropped (so fewer than k may come back).
    pub fn search(
        &self,
        query: Vec<u8>,
        k: u64,
        filter: &Filter,
        max_distance: Option<f64>,
    ) -> Result<Vec<Value>, String> {
        let sql = format!(
            "SELECT id, distance, text, metadata FROM \"{}\" WHERE embedding MATCH ? AND k = ?{} ORDER BY distance",
            self.name,
            filter.and_clause()
        );
        let mut values = vec![SqlValue::Blob(query), SqlValue::Integer(k as i64)];
        values.extend(filter.values.iter().cloned());

        let mut stmt = self.conn.prepare(&sql).map_err(wrap)?;
        let mut rows = stmt.query(params_from_iter(values)).map_err(wrap)?;
        let mut out = Vec::new();
        while let Some(row) = rows.next().map_err(wrap)? {
            let distance: Option<f64> = row.get(1).map_err(wrap)?;
            if let Some(max) = max_distance
                && distance.is_none_or(|d| d > max)
            {
                break; // ordered by distance: every later one is farther
            }
            out.push(json!({
                "id": row.get::<_, String>(0).map_err(wrap)?,
                "distance": distance,
                "text": row.get::<_, Option<String>>(2).map_err(wrap)?,
                "metadata": metadata_value(row.get(3).map_err(wrap)?),
            }));
        }
        Ok(out)
    }

    /// The chunk with this id, embedding included, or None.
    pub fn get(&self, id: &str) -> Result<Option<Value>, String> {
        let sql = format!(
            "SELECT embedding, text, metadata FROM \"{}\" WHERE id = ?",
            self.name
        );
        self.conn
            .query_row(&sql, params![id], |row| {
                let blob: Vec<u8> = row.get(0)?;
                Ok(json!({
                    "id": id,
                    "text": row.get::<_, Option<String>>(1)?,
                    "metadata": metadata_value(row.get(2)?),
                    "embedding": decode_vector(&blob),
                }))
            })
            .optional()
            .map_err(wrap)
    }

    /// Deletes one chunk; true when it existed.
    pub fn delete(&self, id: &str) -> Result<bool, String> {
        self.writable("delete")?;
        let sql = format!("DELETE FROM \"{}\" WHERE id = ?", self.name);
        Ok(self.conn.execute(&sql, params![id]).map_err(wrap)? > 0)
    }

    /// Deletes every chunk the (non-empty) filter matches; returns how many.
    pub fn delete_where(&self, filter: &Filter) -> Result<u64, String> {
        self.writable("deleteWhere")?;
        if filter.is_empty() {
            return Err("filter: required — deleteWhere never deletes a whole collection".into());
        }
        let sql = format!(
            "DELETE FROM \"{}\" WHERE {}",
            self.name,
            filter.conds.join(" AND ")
        );
        let tx = Transaction::new_unchecked(&self.conn, TransactionBehavior::Immediate).map_err(wrap)?;
        let n = tx
            .execute(&sql, params_from_iter(filter.values.iter()))
            .map_err(wrap)?;
        tx.commit().map_err(wrap)?;
        Ok(n as u64)
    }

    /// How many chunks pass the filter (all of them without one).
    pub fn count(&self, filter: &Filter) -> Result<u64, String> {
        let mut sql = format!("SELECT count(*) FROM \"{}\"", self.name);
        if !filter.is_empty() {
            sql.push_str(&format!(" WHERE {}", filter.conds.join(" AND ")));
        }
        let n: i64 = self
            .conn
            .query_row(&sql, params_from_iter(filter.values.iter()), |r| r.get(0))
            .map_err(wrap)?;
        Ok(n as u64)
    }

    /// The collection's shape and size.
    pub fn info(&self) -> Result<Value, String> {
        let version: String = self
            .conn
            .query_row("SELECT vec_version()", [], |r| r.get(0))
            .map_err(wrap)?;
        Ok(json!({
            "collection": self.name,
            "dimensions": self.schema.dimensions,
            "metric": self.schema.metric.as_str(),
            "filterable": Value::Object(
                self.schema.filterable.iter().map(|(n, t)| (n.clone(), t.as_str().into())).collect()
            ),
            "count": self.count(&Filter::default())?,
            "read_only": self.read_only,
            "sqlite_vec": version,
        }))
    }

    fn writable(&self, op: &str) -> Result<(), String> {
        if self.read_only {
            return Err(format!("{op} is disabled (read_only: true)"));
        }
        Ok(())
    }
}

impl Filter {
    fn push_in(&mut self, col: &str, ty: ColType, list: &Value, what: &str) -> Result<(), String> {
        if ty == ColType::Boolean {
            return Err(format!("{what}: a boolean column takes only eq and ne"));
        }
        let items = match list {
            Value::Array(items) if !items.is_empty() => items,
            Value::Array(_) => return Err(format!("{what}: an empty list matches nothing")),
            v => return Err(format!("{what}: expected a list, got {}", json_type(v))),
        };
        for (i, v) in items.iter().enumerate() {
            self.values.push(typed(ty, v, &format!("{what}[{i}]"))?);
        }
        let marks = vec!["?"; items.len()].join(", ");
        self.conds.push(format!("{col} IN ({marks})"));
        Ok(())
    }
}

/// Reads the recorded shape of collection name, None when it has none, or
/// creates the collection (read-write only) from the declaration.
fn ensure_collection(
    conn: &Connection,
    name: &str,
    declared: &Declared,
    read_only: bool,
    path: &str,
) -> Result<Schema, String> {
    if let Some(stored) = read_schema(conn, name)? {
        declared.check(&stored, name)?;
        return Ok(stored);
    }
    if read_only {
        return Err(format!(
            "collection {name:?} does not exist in {path} — it is created by a declaration with read_only: false (and dimensions)"
        ));
    }
    let schema = declared.for_create(name)?;
    let tx = Transaction::new_unchecked(conn, TransactionBehavior::Immediate).map_err(wrap)?;
    tx.execute_batch(&format!(
        "CREATE TABLE IF NOT EXISTS {META_TABLE} (
            name TEXT PRIMARY KEY COLLATE NOCASE,
            dimensions INTEGER NOT NULL,
            metric TEXT NOT NULL,
            filterable TEXT NOT NULL,
            created_by TEXT NOT NULL,
            created_at TEXT NOT NULL DEFAULT (datetime('now'))
        )"
    ))
    .map_err(wrap)?;
    // Another process may have created it since the read above.
    if let Some(stored) = read_schema(&tx, name)? {
        declared.check(&stored, name)?;
        return Ok(stored);
    }
    if table_exists(&tx, name)? {
        return Err(format!(
            "{path} already has a table named {name:?} that is not a collection of this package"
        ));
    }
    tx.execute_batch(&schema.create_sql(name)).map_err(wrap)?;
    tx.execute(
        &format!("INSERT INTO {META_TABLE} (name, dimensions, metric, filterable, created_by) VALUES (?, ?, ?, ?, ?)"),
        params![
            name,
            schema.dimensions as i64,
            schema.metric.as_str(),
            Value::Object(
                schema.filterable.iter().map(|(n, t)| (n.clone(), t.as_str().into())).collect()
            )
            .to_string(),
            format!("{} {}", crate::EXT_ID, crate::EXT_VERSION),
        ],
    )
    .map_err(wrap)?;
    tx.commit().map_err(wrap)?;
    Ok(schema)
}

fn read_schema(conn: &Connection, name: &str) -> Result<Option<Schema>, String> {
    if !table_exists(conn, META_TABLE)? {
        return Ok(None);
    }
    let row: Option<(i64, String, String)> = conn
        .query_row(
            &format!("SELECT dimensions, metric, filterable FROM {META_TABLE} WHERE name = ?"),
            params![name],
            |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
        )
        .optional()
        .map_err(wrap)?;
    let Some((dimensions, metric, filterable)) = row else {
        return Ok(None);
    };
    if !table_exists(conn, name)? {
        return Err(format!(
            "collection {name:?} is recorded in {META_TABLE} but its table is missing"
        ));
    }
    let filterable = match serde_json::from_str::<Value>(&filterable) {
        Ok(Value::Object(m)) => filterable_columns(&m)?,
        _ => {
            return Err(format!(
                "collection {name:?}: unreadable filterable record {filterable:?}"
            ));
        }
    };
    Ok(Some(Schema {
        dimensions: dimensions as usize,
        metric: Metric::parse(&metric)?,
        filterable,
    }))
}

fn table_exists(conn: &Connection, name: &str) -> Result<bool, String> {
    conn.query_row(
        "SELECT 1 FROM sqlite_schema WHERE type IN ('table', 'view') AND name = ? COLLATE NOCASE",
        params![name],
        |_| Ok(()),
    )
    .optional()
    .map(|r| r.is_some())
    .map_err(wrap)
}

/// Binds a JSON value to a filterable column of type ty.
fn typed(ty: ColType, v: &Value, what: &str) -> Result<SqlValue, String> {
    match (ty, v) {
        (ColType::Text, Value::String(s)) => Ok(SqlValue::Text(s.clone())),
        (ColType::Integer, Value::Number(_)) => whole(v)
            .map(SqlValue::Integer)
            .ok_or_else(|| format!("{what}: expected a whole number, got {v}")),
        (ColType::Float, Value::Number(n)) => Ok(SqlValue::Real(n.as_f64().unwrap_or(f64::NAN))),
        (ColType::Boolean, Value::Bool(b)) => Ok(SqlValue::Integer(*b as i64)),
        (_, Value::Null) => Err(format!(
            "{what}: null — sqlite-vec metadata columns cannot be NULL"
        )),
        _ => Err(format!("{what}: expected {}, got {}", ty.as_str(), json_type(v))),
    }
}

/// A whole number, whether it arrived as 5 or 5.0 (mhl has one number type).
pub fn whole(v: &Value) -> Option<i64> {
    let n = v.as_number()?;
    if let Some(i) = n.as_i64() {
        return Some(i);
    }
    let f = n.as_f64()?;
    (f.fract() == 0.0 && f.abs() < 9.0e15).then_some(f as i64)
}

/// A float32 BLOB as JSON numbers, each printed as its shortest float32 form
/// (0.1, not 0.10000000149011612).
fn decode_vector(blob: &[u8]) -> Value {
    Value::Array(
        blob.chunks_exact(4)
            .map(|b| {
                let f = f32::from_le_bytes([b[0], b[1], b[2], b[3]]);
                let short: f64 = f.to_string().parse().unwrap_or(f as f64);
                serde_json::Number::from_f64(short).map_or(Value::Null, Value::Number)
            })
            .collect(),
    )
}

fn metadata_value(text: Option<String>) -> Value {
    text.and_then(|t| serde_json::from_str(&t).ok())
        .unwrap_or_else(|| Value::Object(Map::new()))
}

pub fn json_type(v: &Value) -> &'static str {
    match v {
        Value::Null => "null",
        Value::Bool(_) => "a bool",
        Value::Number(_) => "a number",
        Value::String(_) => "a string",
        Value::Array(_) => "an array",
        Value::Object(_) => "an object",
    }
}

// Errors carry no prefix here: main.rs adds "rag-sqlite-vec: <op>:" once.
fn err(msg: &str) -> String {
    msg.to_string()
}

fn wrap(e: rusqlite::Error) -> String {
    e.to_string()
}
