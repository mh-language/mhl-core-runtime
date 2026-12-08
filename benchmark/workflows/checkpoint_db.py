"""O SQLite dos workflows LangGraph, tão durável quanto os checkpoints do MHL.

O MHL grava cada checkpoint num arquivo temporário e o renomeia, sem fsync: o checkpoint
sobrevive à queda do processo, não à do sistema operacional. Em WAL, synchronous=NORMAL dá a
mesma garantia ao LangGraph: cada commit está no WAL antes do passo seguinte, sem fsync por
commit. O padrão do SQLite (FULL) faz fsync a cada commit, o que no Linux com disco de rede
(EBS) domina o custo de cada passo; BENCH_SQLITE_SYNC=FULL mede essa variante.
"""
import os
import sqlite3


def sqlite_sync() -> str:
    value = os.environ.get("BENCH_SQLITE_SYNC", "NORMAL").upper()
    if value not in ("NORMAL", "FULL"):
        raise ValueError(f"BENCH_SQLITE_SYNC={value}")
    return value


def checkpoint_db(path: str) -> sqlite3.Connection:
    """Uma conexão para o SqliteSaver, em WAL e com o synchronous escolhido."""
    conn = sqlite3.connect(path, check_same_thread=False)
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute(f"PRAGMA synchronous={sqlite_sync()}")
    return conn


def node_cache(path: str):
    """O cache de nó (SqliteCache), com o mesmo synchronous do checkpoint. O SqliteCache abre
    a própria conexão e não aceita outra; o pragma vale por conexão."""
    from langgraph.cache.sqlite import SqliteCache

    cache = SqliteCache(path=path)
    cache._conn.execute(f"PRAGMA synchronous={sqlite_sync()}")
    return cache
