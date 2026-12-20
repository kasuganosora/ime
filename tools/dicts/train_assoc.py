#!/usr/bin/env python3
"""Train a tiny 16->32->16->1 association ranker and export IMAR v1."""

from __future__ import annotations

import argparse
import pathlib
import struct
import time

import numpy as np

IN_DIM = 16
H1 = 32
H2 = 16


def load_training_data(path: pathlib.Path):
    raw = path.read_bytes()
    magic, ver, dim = struct.unpack_from("<4sII", raw, 0)
    if magic != b"TRNA" or ver != 1 or dim != IN_DIM:
        raise SystemExit(f"bad train header {(magic, ver, dim)}")
    pos = 12
    queries = []
    while pos < len(raw):
        _qid, n_cand, target = struct.unpack_from("<IIi", raw, pos)
        pos += 12
        block = np.frombuffer(raw, dtype="<f4", count=n_cand * IN_DIM, offset=pos).reshape(n_cand, IN_DIM)
        pos += n_cand * IN_DIM * 4
        queries.append((block.copy(), int(target)))
    return queries


def forward(x, w0, b0, w1, b1, w2, b2):
    h1 = np.maximum(x @ w0.T + b0, 0.0)
    h2 = np.maximum(h1 @ w1.T + b1, 0.0)
    return h2 @ w2 + b2


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="/tmp/dicts_assoc_train.bin")
    ap.add_argument("--out", default="dicts/imecore_assoc_rank.bin")
    ap.add_argument("--epochs", type=int, default=18)
    args = ap.parse_args()

    rng = np.random.default_rng(7)
    queries = load_training_data(pathlib.Path(args.data))
    w0 = rng.normal(0, 0.08, size=(H1, IN_DIM)).astype(np.float32)
    b0 = np.zeros(H1, dtype=np.float32)
    w1 = rng.normal(0, 0.08, size=(H2, H1)).astype(np.float32)
    b1 = np.zeros(H2, dtype=np.float32)
    w2 = rng.normal(0, 0.08, size=(H2,)).astype(np.float32)
    b2 = np.float32(0.0)
    lr = 0.003
    t0 = time.time()
    for epoch in range(args.epochs):
        rng.shuffle(queries)
        loss_sum = 0.0
        n_pair = 0
        hit = 0
        for feats, target in queries:
            scores = forward(feats, w0, b0, w1, b1, w2, b2)
            if int(np.argmax(scores)) == target:
                hit += 1
            pos = feats[target]
            for j, neg in enumerate(feats):
                if j == target:
                    continue
                # Pairwise logistic ranking on (gold, negative).
                xp = pos
                xn = neg
                h1p = np.maximum(xp @ w0.T + b0, 0.0)
                h2p = np.maximum(h1p @ w1.T + b1, 0.0)
                sp = float(h2p @ w2 + b2)
                h1n = np.maximum(xn @ w0.T + b0, 0.0)
                h2n = np.maximum(h1n @ w1.T + b1, 0.0)
                sn = float(h2n @ w2 + b2)
                diff = sp - sn
                # d/ds sigmoid(-diff) ; maximize gold over negative
                g = 1.0 / (1.0 + np.exp(np.clip(diff, -20, 20)))
                loss_sum += float(np.log1p(np.exp(-np.clip(diff, -20, 20))))
                n_pair += 1

                def backward(x, h1, h2, scale):
                    nonlocal w0, b0, w1, b1, w2, b2
                    dw2 = scale * h2
                    db2 = scale
                    dh2 = scale * w2
                    dh2 *= (h2 > 0).astype(np.float32)
                    dw1 = np.outer(dh2, h1)
                    db1 = dh2
                    dh1 = dh2 @ w1
                    dh1 *= (h1 > 0).astype(np.float32)
                    dw0 = np.outer(dh1, x)
                    db0 = dh1
                    w2 += lr * dw2
                    b2 += lr * db2
                    w1 += lr * dw1
                    b1 += lr * db1
                    w0 += lr * dw0
                    b0 += lr * db0
                    np.clip(w0, -2.0, 2.0, out=w0)
                    np.clip(w1, -2.0, 2.0, out=w1)
                    np.clip(w2, -2.0, 2.0, out=w2)

                backward(xp, h1p, h2p, g)
                backward(xn, h1n, h2n, -g)
        print(
            f"epoch {epoch + 1}/{args.epochs} loss={loss_sum / max(n_pair, 1):.4f} "
            f"top1={hit / max(len(queries), 1):.3f} ({time.time() - t0:.1f}s)"
        )
        lr *= 0.92

    out = pathlib.Path(args.out)
    with out.open("wb") as f:
        f.write(struct.pack("<4sIIII", b"IMAR", 1, IN_DIM, H1, H2))
        for arr in (w0, b0, w1, b1, w2, np.array([b2], dtype=np.float32)):
            f.write(np.asarray(arr, dtype="<f4").tobytes())
    print(f"[assoc-rank] wrote {out} size={out.stat().st_size}")


if __name__ == "__main__":
    main()
