# The Python · psycopg app TestDockerDrivers runs in its own container,
# outside the cluster's containers: the Connect page's psycopg snippet
# (psycopg.connect with DATABASE_URL as it is), then one numbered insert
# every 200 ms. When a write fails it opens a new connection the same way
# (a plain retry loop, as an app would have). Log lines: see pgxapp.
import os, time
import psycopg

LOG = open(os.environ["LOG"], "a", buffering=1)
SNIP = os.environ["SNIPPET"]


def ms():
    return int(time.time() * 1000)


def connect():
    return psycopg.connect(os.environ["DATABASE_URL"], autocommit=True)


conn = connect()
LOG.write("tls %s\n" % conn.execute("SELECT ssl::text FROM pg_stat_ssl WHERE pid = pg_backend_pid()").fetchone()[0])
n = 0
while True:
    n += 1
    try:
        if conn is None:
            conn = connect()
        conn.execute("INSERT INTO drv (snippet, n) VALUES (%s, %s)", (SNIP, n))
        LOG.write(f"ack {n} {ms()}\n")
    except Exception as e:
        LOG.write(f"err {n} {ms()} {str(e).replace(chr(10), ' ')}\n")
        try:
            if conn is not None:
                conn.close()
        except Exception:
            pass
        conn = None
    time.sleep(0.2)
