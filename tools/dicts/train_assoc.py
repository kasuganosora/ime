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


def build_pairs(queries):
    pos_list = []
    neg_list = []
    for feats, target in queries:
        if target < 0 or target >= len(feats):
            continue
        pos = feats[target]
        for j, neg in enumerate(feats):
            if j != target:
                pos_list.append(pos)
                neg_list.append(neg)
    return np.asarray(pos_list, dtype=np.float32), np.asarray(neg_list, dtype=np.float32)


def eval_top1(queries, w0, b0, w1, b1, w2, b2) -> float:
    if not queries:
        return 0.0
    hit = 0
    for feats, target in queries:
        scores = forward(feats, w0, b0, w1, b1, w2, b2)
        if int(np.argmax(scores)) == target:
            hit += 1
    return hit / len(queries)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="/tmp/dicts_assoc_train.bin")
    ap.add_argument("--out", default="dicts/imecore_assoc_rank.bin")
    ap.add_argument("--epochs", type=int, default=18)
    ap.add_argument("--batch-size", type=int, default=512)
    args = ap.parse_args()

    rng = np.random.default_rng(7)
    queries = load_training_data(pathlib.Path(args.data))
    x_pos, x_neg = build_pairs(queries)
    n_pairs = len(x_pos)

    w0 = rng.normal(0, 0.08, size=(H1, IN_DIM)).astype(np.float32)
    b0 = np.zeros(H1, dtype=np.float32)
    w1 = rng.normal(0, 0.08, size=(H2, H1)).astype(np.float32)
    b1 = np.zeros(H2, dtype=np.float32)
    w2 = rng.normal(0, 0.08, size=(H2,)).astype(np.float32)
    b2 = np.float32(0.0)
    params = {"w0": w0, "b0": b0, "w1": w1, "b1": b1, "w2": w2}
    m_st = {k: np.zeros_like(v) for k, v in params.items()}
    v_st = {k: np.zeros_like(v) for k, v in params.items()}
    step = 0
    lr = 4e-3
    t0 = time.time()
    for epoch in range(args.epochs):
        perm = rng.permutation(n_pairs)
        loss_sum = 0.0
        for start in range(0, n_pairs, args.batch_size):
            idx = perm[start : start + args.batch_size]
            xp = x_pos[idx]
            xn = x_neg[idx]
            bsz = float(len(idx))

            h1p = np.maximum(xp @ params["w0"].T + params["b0"], 0.0)
            h2p = np.maximum(h1p @ params["w1"].T + params["b1"], 0.0)
            sp = h2p @ params["w2"] + b2

            h1n = np.maximum(xn @ params["w0"].T + params["b0"], 0.0)
            h2n = np.maximum(h1n @ params["w1"].T + params["b1"], 0.0)
            sn = h2n @ params["w2"] + b2

            diff = np.clip(sp - sn, -20.0, 20.0)
            loss_sum += float(np.logaddexp(0.0, -diff).sum())
            # Minimize log(1 + exp(-diff)) => dL/ddiff = -sigmoid(-diff)
            neg_grad = -(1.0 / (1.0 + np.exp(diff))) / bsz  # [B]

            grads = {}
            grads["w2"] = neg_grad @ (h2p - h2n)
            dh2p = np.outer(neg_grad, params["w2"]) * (h2p > 0.0)
            dh2n = np.outer(-neg_grad, params["w2"]) * (h2n > 0.0)
            grads["w1"] = dh2p.T @ h1p + dh2n.T @ h1n
            grads["b1"] = dh2p.sum(axis=0) + dh2n.sum(axis=0)

            dh1p = (dh2p @ params["w1"]) * (h1p > 0.0)
            dh1n = (dh2n @ params["w1"]) * (h1n > 0.0)
            grads["w0"] = dh1p.T @ xp + dh1n.T @ xn
            grads["b0"] = dh1p.sum(axis=0) + dh1n.sum(axis=0)

            step += 1
            bc1 = 1.0 - 0.9 ** step
            bc2 = 1.0 - 0.999 ** step
            for k, p in params.items():
                g = grads[k]
                m_st[k] = 0.9 * m_st[k] + 0.1 * g
                v_st[k] = 0.999 * v_st[k] + 0.001 * (g * g)
                p -= lr * (m_st[k] / bc1) / (np.sqrt(v_st[k] / bc2) + 1e-8)
                if k in ("w0", "w1", "w2"):
                    np.clip(p, -2.0, 2.0, out=p)

        if epoch == 0 or (epoch + 1) % 3 == 0 or epoch + 1 == args.epochs:
            acc = eval_top1(queries, params["w0"], params["b0"], params["w1"], params["b1"], params["w2"], b2)
            print(
                f"epoch {epoch + 1}/{args.epochs} loss={loss_sum / max(n_pairs, 1):.4f} "
                f"top1={acc:.3f} ({time.time() - t0:.1f}s)"
            )
        lr *= 0.95

    w0, b0, w1, b1, w2 = params["w0"], params["b0"], params["w1"], params["b1"], params["w2"]

    out = pathlib.Path(args.out)
    with out.open("wb") as f:
        f.write(struct.pack("<4sIIII", b"IMAR", 1, IN_DIM, H1, H2))
        for arr in (w0, b0, w1, b1, w2, np.array([b2], dtype=np.float32)):
            f.write(np.asarray(arr, dtype="<f4").tobytes())
    print(f"[assoc-rank] wrote {out} size={out.stat().st_size}")


if __name__ == "__main__":
    main()
