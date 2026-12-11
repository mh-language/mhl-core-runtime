//! End-to-end through Server::handle_call, with the params the runtime sends.

use super::*;

/// A `call` request for declaration "Docs" with the given props.
fn call(props: &Value, op: &str, args: Value, named: Value) -> Value {
    let props: Vec<Value> = props
        .as_object()
        .unwrap()
        .iter()
        .map(|(k, v)| json!({"name": k, "value": v}))
        .collect();
    json!({
        "declaration": {"kind": "rag", "name": "Docs", "props": props},
        "operation": op,
        "args": args,
        "named_args": named,
    })
}

fn path_in(dir: &tempfile::TempDir, file: &str) -> String {
    dir.path().join(file).to_string_lossy().into_owned()
}

/// A 3-d cosine collection with `source` (text), `year` (integer) and
/// `draft` (boolean) filterable, seeded with four chunks.
struct Fixture {
    _dir: tempfile::TempDir,
    s: Server,
    props: Value,
}

impl Fixture {
    fn new() -> Self {
        let dir = tempfile::tempdir().unwrap();
        let props = json!({
            "path": path_in(&dir, "rag/docs.db"),
            "dimensions": 3,
            "filterable": {"source": "text", "year": "integer", "draft": "bool"},
        });
        let mut f = Fixture {
            _dir: dir,
            s: Server::default(),
            props,
        };
        let n = f.ok(
            "upsertMany",
            json!([[
                {"id": "a", "embedding": [1, 0, 0], "text": "alpha", "metadata": {"source": "a.md", "year": 2020, "draft": false}},
                {"id": "b", "embedding": [0.9, 0.1, 0], "text": "beta", "metadata": {"source": "b.md", "year": 2022, "draft": true, "extra": [1, 2]}},
                {"id": "c", "embedding": [0, 1, 0], "text": "gamma", "metadata": {"source": "a.md", "year": 2024, "draft": false}},
                {"id": "d", "embedding": [0, 0, 1], "metadata": {"source": "c.md", "year": 2026, "draft": false}},
            ]]),
            json!({}),
        );
        assert_eq!(n, json!(4));
        f
    }

    fn run(&mut self, op: &str, args: Value, named: Value) -> Result<Value, String> {
        self.s.handle_call(&call(&self.props, op, args, named))
    }

    fn ok(&mut self, op: &str, args: Value, named: Value) -> Value {
        self.run(op, args, named).unwrap_or_else(|e| panic!("{op}: {e}"))
    }

    fn err(&mut self, op: &str, args: Value, named: Value) -> String {
        match self.run(op, args, named) {
            Ok(v) => panic!("{op}: expected an error, got {v}"),
            Err(e) => e,
        }
    }

    fn ids(&mut self, named: Value) -> Vec<String> {
        let mut named = named;
        named["k"] = named.get("k").cloned().unwrap_or(json!(10));
        self.ok("search", json!([[1, 0, 0]]), named)
            .as_array()
            .unwrap()
            .iter()
            .map(|h| h["id"].as_str().unwrap().to_string())
            .collect()
    }
}

#[test]
fn search_returns_the_nearest_first() {
    let mut f = Fixture::new();
    let hits = f.ok("search", json!([[1, 0, 0], 2]), json!({}));
    let hits = hits.as_array().unwrap();
    assert_eq!(hits.len(), 2);
    assert_eq!(hits[0]["id"], "a");
    assert_eq!(hits[0]["text"], "alpha");
    assert_eq!(hits[0]["metadata"]["source"], "a.md");
    assert!(hits[0]["distance"].as_f64().unwrap() < 1e-6);
    assert_eq!(hits[1]["id"], "b");
    assert_eq!(hits[1]["metadata"]["extra"], json!([1, 2]));
    // A chunk without text has text null and keeps its metadata.
    let d = f.ok("search", json!([[0, 0, 1]]), json!({"k": 1}));
    assert_eq!(d[0]["id"], "d");
    assert_eq!(d[0]["text"], Value::Null);
    // k defaults to 5.
    assert_eq!(
        f.ok("search", json!([[1, 0, 0]]), json!({}))
            .as_array()
            .unwrap()
            .len(),
        4
    );
}

#[test]
fn filters_apply_before_the_k_nearest_are_picked() {
    let mut f = Fixture::new();
    // c is the only a.md chunk besides a; with k=1 and the filter excluding a,
    // c still comes back although b is nearer.
    assert_eq!(
        f.ids(json!({"k": 1, "filter": {"source": "a.md", "year": {"gt": 2020}}})),
        ["c"]
    );
    assert_eq!(f.ids(json!({"filter": {"source": ["c.md", "b.md"]}})), ["b", "d"]);
    assert_eq!(f.ids(json!({"filter": {"source": {"in": ["c.md"]}}})), ["d"]);
    assert_eq!(
        f.ids(json!({"filter": {"year": {"gte": 2022, "lt": 2026}}})),
        ["b", "c"]
    );
    assert_eq!(f.ids(json!({"filter": {"year": {"$lte": 2020}}})), ["a"]);
    assert_eq!(f.ids(json!({"filter": {"draft": true}})), ["b"]);
    assert_eq!(
        f.ids(json!({"filter": {"draft": {"ne": true}, "source": {"ne": "a.md"}}})),
        ["d"]
    );
    // 2022.0 is the integer 2022: mhl has one number type.
    assert_eq!(f.ids(json!({"filter": {"year": 2022.0}})), ["b"]);
    // Text ranges compare lexically; the same filters count and delete.
    assert_eq!(
        f.ids(json!({"filter": {"source": {"gt": "a.md", "lte": "b.md"}}})),
        ["b"]
    );
    assert_eq!(
        f.ok(
            "count",
            json!([{"source": {"gte": "b"}, "year": {"ne": 2022}}]),
            json!({})
        ),
        json!(1)
    );
}

#[test]
fn bad_filters_name_the_problem() {
    let mut f = Fixture::new();
    let q = json!([[1, 0, 0]]);
    let e = f.err("search", q.clone(), json!({"filter": {"lang": "pt"}}));
    assert!(
        e.contains("filter.lang: not a filterable column") && e.contains("source, year, draft"),
        "{e}"
    );
    let e = f.err("search", q.clone(), json!({"filter": {"draft": {"gt": false}}}));
    assert!(
        e.contains("filter.draft.gt: a boolean column takes only eq and ne"),
        "{e}"
    );
    let e = f.err("search", q.clone(), json!({"filter": {"year": {"like": 1}}}));
    assert!(e.contains("filter.year.like: unknown operator"), "{e}");
    let e = f.err("search", q.clone(), json!({"filter": {"year": "2020"}}));
    assert!(e.contains("filter.year: expected integer, got a string"), "{e}");
    let e = f.err("search", q.clone(), json!({"filter": {"year": 2020.5}}));
    assert!(e.contains("expected a whole number"), "{e}");
    let e = f.err("search", q.clone(), json!({"filter": {"source": []}}));
    assert!(e.contains("an empty list"), "{e}");
    let e = f.err("search", q, json!({"filter": "source = 'x'"}));
    assert!(e.contains("filter: expected an object"), "{e}");
}

#[test]
fn upsert_replaces_in_place() {
    let mut f = Fixture::new();
    let meta = json!({"source": "z.md", "year": 1999, "draft": false});
    assert_eq!(
        f.ok("upsert", json!(["e", [0, 1, 1], "eps", meta]), json!({})),
        json!(true)
    );
    // Same id again, now by name: replaced, not duplicated.
    let replaced = f.ok(
        "upsert",
        json!([]),
        json!({"id": "a", "embedding": [0, 0, 1], "text": "alpha v2", "metadata": meta}),
    );
    assert_eq!(replaced, json!(false));
    assert_eq!(f.ok("count", json!([]), json!({})), json!(5));
    let a = f.ok("get", json!(["a"]), json!({}));
    assert_eq!(a["text"], "alpha v2");
    assert_eq!(a["metadata"]["source"], "z.md");
    assert_eq!(a["embedding"], json!([0.0, 0.0, 1.0]));
    // Its filterable columns moved with it.
    assert_eq!(f.ids(json!({"filter": {"source": "z.md"}})), ["e", "a"]);
}

#[test]
fn chunks_are_validated_against_the_collection() {
    let mut f = Fixture::new();
    let meta = json!({"source": "x.md", "year": 2020, "draft": false});
    let e = f.err("upsert", json!(["x", [1, 0]]), json!({"metadata": meta}));
    assert!(e.contains("embedding: expected 3 numbers"), "{e}");
    let e = f.err("upsert", json!(["x", [0, 0, 0]]), json!({"metadata": meta}));
    assert!(e.contains("a zero vector has no cosine distance"), "{e}");
    let e = f.err("upsert", json!(["x", [1, "0", 0]]), json!({"metadata": meta}));
    assert!(e.contains("embedding[1]: expected a number"), "{e}");
    let e = f.err(
        "upsert",
        json!(["x", [1, 0, 0]]),
        json!({"metadata": {"source": "x.md", "draft": true}}),
    );
    assert!(
        e.contains("metadata.year: required") && e.contains("cannot be NULL"),
        "{e}"
    );
    let e = f.err("upsert", json!([7, [1, 0, 0]]), json!({}));
    assert!(e.contains("id: expected a string"), "{e}");
    let e = f.err("search", json!([[1e40, 0, 0]]), json!({}));
    assert!(e.contains("not a finite 32-bit float"), "{e}");
}

#[test]
fn upsert_many_writes_all_or_nothing() {
    let mut f = Fixture::new();
    let good = json!({"id": "n1", "embedding": [1, 1, 0], "metadata": {"source": "n.md", "year": 1, "draft": false}});
    let bad =
        json!({"id": "n2", "embedding": [1, 1], "metadata": {"source": "n.md", "year": 1, "draft": false}});
    let e = f.err("upsertMany", json!([[good, bad]]), json!({}));
    assert!(
        e.starts_with("rag-sqlite-vec: upsertMany: items[1].embedding: expected 3 numbers"),
        "{e}"
    );
    assert_eq!(f.ok("count", json!([]), json!({})), json!(4));
    let e = f.err(
        "upsertMany",
        json!([[{"id": "n3", "embedding": [1, 0, 0], "vector": []}]]),
        json!({}),
    );
    assert!(e.contains("items[0].vector: unknown field"), "{e}");
    // An id repeated in one batch: the later one wins, counted as one insert.
    let again = json!({"id": "n1", "embedding": [0, 1, 1], "text": "second", "metadata": {"source": "n.md", "year": 2, "draft": true}});
    assert_eq!(f.ok("upsertMany", json!([[good, again]]), json!({})), json!(1));
    assert_eq!(f.ok("get", json!(["n1"]), json!({}))["text"], "second");
}

#[test]
fn get_delete_delete_where_and_count() {
    let mut f = Fixture::new();
    assert_eq!(f.ok("get", json!(["nope"]), json!({})), Value::Null);
    assert_eq!(
        f.ok("get", json!(["b"]), json!({}))["embedding"],
        json!([0.9, 0.1, 0.0])
    );
    assert_eq!(f.ok("count", json!([{"source": "a.md"}]), json!({})), json!(2));
    assert_eq!(f.ok("delete", json!(["a"]), json!({})), json!(true));
    assert_eq!(f.ok("delete", json!(["a"]), json!({})), json!(false));
    assert_eq!(
        f.ok("count", json!([]), json!({"filter": {"source": "a.md"}})),
        json!(1)
    );
    let e = f.err("deleteWhere", json!([{}]), json!({}));
    assert!(e.contains("never deletes a whole collection"), "{e}");
    assert_eq!(
        f.ok("deleteWhere", json!([{"source": ["a.md", "c.md"]}]), json!({})),
        json!(2)
    );
    assert_eq!(f.ids(json!({})), ["b"]);
    // A deleted id can be written again.
    let meta = json!({"source": "a.md", "year": 2020, "draft": false});
    assert_eq!(
        f.ok("upsert", json!(["a", [1, 0, 0], "again", meta]), json!({})),
        json!(true)
    );
}

#[test]
fn max_distance_and_k_bounds() {
    let mut f = Fixture::new();
    // cos(a, b) ≈ 0.994 → distance ≈ 0.006; c and d are orthogonal (1.0).
    assert_eq!(f.ids(json!({"max_distance": 0.5})), ["a", "b"]);
    assert_eq!(f.ids(json!({"max_distance": 0})), ["a"]);
    for k in [json!(0), json!(4097), json!(2.5), json!("3")] {
        let e = f.err("search", json!([[1, 0, 0]]), json!({"k": k}));
        assert!(e.contains("k: expected a whole number from 1 to 4096"), "{e}");
    }
    assert_eq!(f.ids(json!({"k": 4096})).len(), 4);
}

#[test]
fn arguments_by_position_or_name() {
    let mut f = Fixture::new();
    let e = f.err("search", json!([[1, 0, 0], 1, {}, 0.5, "extra"]), json!({}));
    assert!(
        e.contains("5 arguments given; it takes embedding, k, filter, max_distance"),
        "{e}"
    );
    let e = f.err("search", json!([[1, 0, 0]]), json!({"top": 3}));
    assert!(e.contains("unknown argument \"top\""), "{e}");
    let e = f.err("search", json!([[1, 0, 0], 2]), json!({"k": 3}));
    assert!(e.contains("\"k\" given both by position and by name"), "{e}");
    // A null positional argument is skipped: filter by position after it.
    assert_eq!(
        f.ok("search", json!([[1, 0, 0], null, {"source": "c.md"}]), json!({}))[0]["id"],
        "d"
    );
    let e = f.err("info", json!([1]), json!({}));
    assert!(e.contains("it takes none"), "{e}");
    let e = f.err("frobnicate", json!([]), json!({}));
    assert!(e.contains("rag-sqlite-vec: frobnicate: unknown operation"), "{e}");
}

#[test]
fn info_reports_the_shape() {
    let mut f = Fixture::new();
    let info = f.ok("info", json!([]), json!({}));
    assert_eq!(info["collection"], "chunks");
    assert_eq!(info["dimensions"], 3);
    assert_eq!(info["metric"], "cosine");
    assert_eq!(
        info["filterable"],
        json!({"source": "text", "year": "integer", "draft": "boolean"})
    );
    assert_eq!(info["count"], 4);
    assert_eq!(info["read_only"], false);
    assert_eq!(info["sqlite_vec"], "v0.1.9");
}

#[test]
fn a_collection_shape_is_fixed_but_may_be_omitted() {
    let mut f = Fixture::new();
    let path = f.props["path"].clone();
    // Omitting every shape property adopts the recorded one.
    f.props = json!({"path": path});
    assert_eq!(f.ok("count", json!([]), json!({})), json!(4));
    assert_eq!(f.ids(json!({"filter": {"draft": true}})), ["b"]);
    // Contradicting one fails, naming both values.
    for (prop, val, want) in [
        (
            "dimensions",
            json!(4),
            "created with dimensions 3, the declaration says 4",
        ),
        (
            "metric",
            json!("l2"),
            "created with metric cosine, the declaration says l2",
        ),
        ("filterable", json!({"source": "text"}), "created with filterable"),
    ] {
        f.props = json!({"path": path});
        f.props[prop] = val;
        let e = f.err("count", json!([]), json!({}));
        assert!(e.contains(want), "{prop}: {e}");
    }
    // The same columns in another order, or spelled with mhl's type names, match.
    f.props =
        json!({"path": path, "filterable": {"draft": "boolean", "year": "integer", "source": "string"}});
    assert_eq!(f.ok("count", json!([]), json!({})), json!(4));
}

#[test]
fn collections_in_one_file_are_independent() {
    let dir = tempfile::tempdir().unwrap();
    let db = path_in(&dir, "multi.db");
    let mut s = Server::default();
    // l2 on 2-d vectors, with a column named like an SQL keyword.
    let notes = json!({"path": db, "collection": "notes", "dimensions": 2, "metric": "l2", "filterable": {"order": "integer"}});
    let tags = json!({"path": db, "collection": "tags", "dimensions": 4});
    s.handle_call(&call(
        &notes,
        "upsert",
        json!(["n", [3, 4]]),
        json!({"metadata": {"order": 1}}),
    ))
    .unwrap();
    s.handle_call(&call(&tags, "upsert", json!(["t", [1, 2, 3, 4]]), json!({})))
        .unwrap();
    let hits = s
        .handle_call(&call(
            &notes,
            "search",
            json!([[0, 0]]),
            json!({"filter": {"order": 1}}),
        ))
        .unwrap();
    assert_eq!(hits[0]["id"], "n");
    assert!((hits[0]["distance"].as_f64().unwrap() - 5.0).abs() < 1e-6);
    let count = |s: &mut Server, p: &Value| s.handle_call(&call(p, "count", json!([]), json!({}))).unwrap();
    assert_eq!(count(&mut s, &notes), json!(1));
    assert_eq!(count(&mut s, &tags), json!(1));
}

#[test]
fn read_only_reads_and_refuses_writes() {
    let mut f = Fixture::new();
    let path = f.props["path"].clone();
    f.props = json!({"path": path, "read_only": true});
    assert_eq!(f.ids(json!({"k": 1})), ["a"]);
    let meta = json!({"source": "x.md", "year": 1, "draft": false});
    let e = f.err("upsert", json!(["x", [1, 0, 0], "x", meta]), json!({}));
    assert!(e.contains("upsert is disabled (read_only: true)"), "{e}");
    for op in ["delete", "deleteWhere"] {
        let arg = if op == "delete" {
            json!("a")
        } else {
            json!({"source": "a.md"})
        };
        let e = f.err(op, json!([arg]), json!({}));
        assert!(e.contains("is disabled (read_only: true)"), "{op}: {e}");
    }
    // A collection that was never created cannot be read.
    f.props = json!({"path": path, "read_only": true, "collection": "other"});
    let e = f.err("count", json!([]), json!({}));
    assert!(e.contains("collection \"other\" does not exist"), "{e}");
}

#[test]
fn opening_needs_what_it_creates_with() {
    let dir = tempfile::tempdir().unwrap();
    let mut s = Server::default();
    let mut try_open = |props: Value| {
        s.handle_call(&call(&props, "count", json!([]), json!({})))
            .unwrap_err()
    };
    let e = try_open(json!({}));
    assert!(e.contains("`path` is required"), "{e}");
    let e = try_open(json!({"path": path_in(&dir, "a.db")}));
    assert!(e.contains("`dimensions` is required to create it"), "{e}");
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 0}));
    assert!(
        e.contains("dimensions must be a whole number from 1 to 8192"),
        "{e}"
    );
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "metric": "dot"}));
    assert!(e.contains("metric \"dot\" is not one of cosine, l2, l1"), "{e}");
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "collection": "a b"}));
    assert!(e.contains("is not a table name"), "{e}");
    let e = try_open(
        json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "collection": "mhl_rag_collections"}),
    );
    assert!(e.contains("reserved table name"), "{e}");
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "filterable": {"text": "text"}}));
    assert!(e.contains("\"text\" is reserved"), "{e}");
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "filterable": {"tags": "json"}}));
    assert!(
        e.contains("filterable.tags: \"json\" is not a column type"),
        "{e}"
    );
    let e = try_open(json!({"path": path_in(&dir, "a.db"), "dimensions": 3, "filterable": ["source"]}));
    assert!(e.contains("filterable must be an object"), "{e}");
}

#[test]
fn a_foreign_table_is_never_taken_over() {
    let dir = tempfile::tempdir().unwrap();
    let db = path_in(&dir, "foreign.db");
    rusqlite::Connection::open(&db)
        .unwrap()
        .execute_batch("CREATE TABLE chunks (x INTEGER)")
        .unwrap();
    let mut s = Server::default();
    let e = s
        .handle_call(&call(
            &json!({"path": db, "dimensions": 3}),
            "count",
            json!([]),
            json!({}),
        ))
        .unwrap_err();
    assert!(e.contains("already has a table named \"chunks\""), "{e}");
}

#[test]
fn connections_are_capped() {
    let dir = tempfile::tempdir().unwrap();
    let mut s = Server::default();
    let props = |i: usize| json!({"path": path_in(&dir, &format!("{i}.db")), "dimensions": 2});
    for i in 0..=MAX_CONNS {
        s.handle_call(&call(&props(i), "count", json!([]), json!({})))
            .unwrap();
    }
    assert_eq!(s.conns.len(), MAX_CONNS);
    s.handle_call(&call(&props(0), "upsert", json!(["x", [1, 0]]), json!({})))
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
