#!/usr/bin/env python3
"""
train_rerank.py — Train imecore Wide&Deep 101->168->168->1 MLP reranker from scratch
                  on open-source dicts candidate features and export IMCM v1 binary.

Architecture (matches core/mlp.go scoreArray exactly):
  h1  = ReLU(x @ W0^T + b0)          [B, 168]
  h2  = ReLU(h1 @ W1^T + b1)         [B, 168]
  out = h2 @ w2_h + x @ w2_f         [B]

Loss:
  Pairwise logistic ranking loss (RankNet / LambdaRank-weighted) on (pos, neg) candidate pairs
  within each query, plus L2 weight decay (AdamW) so scores stay smooth and well-calibrated.
"""

import argparse
import pathlib
import struct
import time
import numpy as np

IN_DIM = 101
H_DIM = 168
CONCAT_DIM = H_DIM + IN_DIM


def load_training_data(path: pathlib.Path):
    raw = path.read_bytes()
    magic, ver, dim = struct.unpack_from("<4sII", raw, 0)
    assert magic == b"TRND" and ver == 1 and dim == IN_DIM, f"bad header {(magic, ver, dim)}"
    pos = 12
    queries = []
    row_stride = (2 + IN_DIM) * 4
    while pos < len(raw):
        qid, n_cand, target_idx = struct.unpack_from("<IIi", raw, pos)
        pos += 12
        block = np.frombuffer(raw, dtype="<f4", count=n_cand * (2 + IN_DIM), offset=pos).reshape(n_cand, 2 + IN_DIM)
        pos += n_cand * row_stride
        base_scores = block[:, 0].copy()
        overlaps = block[:, 1].copy()
        feats = block[:, 2:].copy()
        queries.append((qid, target_idx, base_scores, overlaps, feats))
    return queries


# Feature indices in core/features.go whose direction is monotonically tied to unigram commonness:
#   f[23] = turnCorpusFreq(freq)         (higher => more common)
#   f[25] = turnSysFreq(rawCost)         (higher => more common)
#   f[37] = sumCost / (nWords*sysFreqHi) (higher => RARER / higher cost)
#   f[38] = turnSysFreq(minCost)         (higher => more common)
#   f[39] = turnSysFreq(maxCost)         (higher => more common)
#   f[82] = turnSysFreq(pathCosts[0])    (higher => more common)
POS_FREQ_DIMS = (23, 25, 38, 39, 82)
NEG_COST_DIMS = (37,)


def make_rare_counterfactual(x: np.ndarray) -> np.ndarray:
    """Create a synthetic rare-word twin (rawCost ~ 1980..2046) sharing the same structure/rank context."""
    y = x.copy()
    y[23] = 0.004  # turnCorpusFreq(1)
    y[25] = 0.008  # turnSysFreq(2035)
    y[37] = max(float(x[37]), 0.97)
    y[38] = min(float(x[38]), 0.02)
    y[39] = 0.008
    y[40] = max(0.0, float(y[38] - y[39]))
    if y[82] > 0:
        y[82] = 0.008
    return y


def build_pairs(queries, max_neg_per_query=10, rng=None):
    """Build (x_pos, x_neg, weight) ranking pairs:
    1) Target vs negatives (unbiased across tail ranks so #2/#3 common homophones stay above rare tail words)
    2) Frequency-consistent graded negative-vs-negative ordering pairs so ranks #2..#20
       stay smoothly calibrated by Viterbi score and word commonness
    3) Counterfactual common-vs-rare pairs enforcing strict unigram frequency monotonicity.
    """
    pos_list = []
    neg_list = []
    wt_list = []
    for _, target_idx, base_scores, overlaps, feats in queries:
        n = len(feats)
        if target_idx < 0 or target_idx >= n:
            continue
        x_pos = feats[target_idx]
        neg_indices = [i for i in range(n) if i != target_idx]
        if len(neg_indices) > max_neg_per_query:
            hard = neg_indices[:5]
            rest = neg_indices[5:]
            chosen = rng.choice(rest, size=max_neg_per_query - len(hard), replace=False).tolist()
            sampled_negs = hard + chosen
        else:
            sampled_negs = neg_indices

        for ni in sampled_negs:
            pos_list.append(x_pos)
            neg_list.append(feats[ni])
            # Penalize candidates sitting above target_idx harder, but do NOT penalize rank 1..2
            # harder than rank 3..20 when target_idx == 0 (otherwise #2/#3 common homophones get crushed).
            rank_w = 2.0 if ni < target_idx else 1.0
            ov_w = 1.0 - 0.3 * float(overlaps[ni])
            wt_list.append(rank_w * ov_w)

        # Graded ordering pairs among negatives that agree on both Viterbi score and word commonness
        m = len(neg_indices)
        if m >= 3:
            pair_count = 0
            for a_pos in range(0, min(m - 1, 12)):
                b_pos = min(m - 1, a_pos + 1 + int(rng.integers(0, max(1, m - a_pos - 1))))
                ia, ib = neg_indices[a_pos], neg_indices[b_pos]
                if base_scores[ia] > base_scores[ib] + 0.04 and feats[ia, 25] >= feats[ib, 25] - 0.02:
                    pos_list.append(feats[ia])
                    neg_list.append(feats[ib])
                    wt_list.append(0.65)
                    pair_count += 1
                    if pair_count >= 8:
                        break

        # Counterfactual frequency-monotonicity pair on a non-top candidate (keeps tail common > rare)
        probe_idx = neg_indices[0] if neg_indices else target_idx
        if feats[probe_idx, 25] >= 0.45 and feats[probe_idx, 43] == 0.0:
            pos_list.append(feats[probe_idx])
            neg_list.append(make_rare_counterfactual(feats[probe_idx]))
            wt_list.append(0.55)

    return (
        np.asarray(pos_list, dtype=np.float32),
        np.asarray(neg_list, dtype=np.float32),
        np.asarray(wt_list, dtype=np.float32),
    )


class WideDeepMLP:
    def __init__(self, seed=20261218):
        rng = np.random.default_rng(seed)
        self.W0 = (rng.standard_normal((H_DIM, IN_DIM)) * np.sqrt(2.0 / IN_DIM)).astype(np.float32)
        self.b0 = np.zeros(H_DIM, dtype=np.float32)
        self.W1 = (rng.standard_normal((H_DIM, H_DIM)) * np.sqrt(2.0 / H_DIM)).astype(np.float32)
        self.b1 = np.zeros(H_DIM, dtype=np.float32)
        self.w2_h = (rng.standard_normal(H_DIM) * np.sqrt(1.0 / H_DIM)).astype(np.float32)
        self.w2_f = np.zeros(IN_DIM, dtype=np.float32)

        self.params = ["W0", "b0", "W1", "b1", "w2_h", "w2_f"]
        self.m = {k: np.zeros_like(getattr(self, k)) for k in self.params}
        self.v = {k: np.zeros_like(getattr(self, k)) for k in self.params}
        self.step = 0

    def forward_cache(self, x):
        z1 = x @ self.W0.T + self.b0
        h1 = np.maximum(z1, 0.0)
        z2 = h1 @ self.W1.T + self.b1
        h2 = np.maximum(z2, 0.0)
        out = h2 @ self.w2_h + x @ self.w2_f
        return out, (x, h1, h2)

    def predict(self, x):
        h1 = np.maximum(x @ self.W0.T + self.b0, 0.0)
        h2 = np.maximum(h1 @ self.W1.T + self.b1, 0.0)
        return h2 @ self.w2_h + x @ self.w2_f

    def backward_single(self, d_out, cache):
        x, h1, h2 = cache
        grads = {}
        grads["w2_h"] = d_out @ h2
        grads["w2_f"] = d_out @ x
        d_h2 = np.outer(d_out, self.w2_h)
        d_z2 = d_h2 * (h2 > 0.0)
        grads["W1"] = d_z2.T @ h1
        grads["b1"] = d_z2.sum(axis=0)
        d_h1 = d_z2 @ self.W1
        d_z1 = d_h1 * (h1 > 0.0)
        grads["W0"] = d_z1.T @ x
        grads["b0"] = d_z1.sum(axis=0)
        return grads

    def adamw_step(self, grads, lr, wd=1e-4, beta1=0.9, beta2=0.999, eps=1e-8):
        self.step += 1
        bc1 = 1.0 - beta1 ** self.step
        bc2 = 1.0 - beta2 ** self.step
        for k in self.params:
            p = getattr(self, k)
            g = grads[k]
            self.m[k] = beta1 * self.m[k] + (1.0 - beta1) * g
            self.v[k] = beta2 * self.v[k] + (1.0 - beta2) * (g * g)
            m_hat = self.m[k] / bc1
            v_hat = self.v[k] / bc2
            if k in ("W0", "W1", "w2_h", "w2_f"):
                p -= lr * wd * p
            p -= lr * m_hat / (np.sqrt(v_hat) + eps)
        # Project wide skip weights onto frequency-monotonic cone (common >= rare)
        for idx in POS_FREQ_DIMS:
            if self.w2_f[idx] < 0.0:
                self.w2_f[idx] = 0.0
        for idx in NEG_COST_DIMS:
            if self.w2_f[idx] > 0.0:
                self.w2_f[idx] = 0.0

    def save_imcm(self, path: pathlib.Path, flags: int = 1):
        w2 = np.concatenate([self.w2_h, self.w2_f]).astype("<f4")
        with path.open("wb") as f:
            f.write(struct.pack("<4sIIIII", b"IMCM", 1, IN_DIM, H_DIM, H_DIM, flags))
            f.write(self.W0.astype("<f4").tobytes())
            f.write(self.b0.astype("<f4").tobytes())
            f.write(self.W1.astype("<f4").tobytes())
            f.write(self.b1.astype("<f4").tobytes())
            f.write(w2.tobytes())


def evaluate(model: WideDeepMLP, queries):
    base_top1 = base_top3 = base_mrr = 0.0
    mlp_top1 = mlp_top3 = mlp_mrr = 0.0
    gated_top1 = gated_top3 = gated_mrr = 0.0
    n = len(queries)
    for _, target_idx, _, _, feats in queries:
        # Baseline order is 0..k-1
        if target_idx == 0:
            base_top1 += 1
        if target_idx < 3:
            base_top3 += 1
        base_mrr += 1.0 / (target_idx + 1)

        scores = model.predict(feats)
        order = np.argsort(-scores, kind="stable")
        rank = int(np.where(order == target_idx)[0][0])
        if rank == 0:
            mlp_top1 += 1
        if rank < 3:
            mlp_top3 += 1
        mlp_mrr += 1.0 / (rank + 1)

        # With imecore's top-1 protection gate (matches core/rerank.go)
        g_order = order if order[0] == 0 else np.arange(len(feats))
        g_rank = int(np.where(g_order == target_idx)[0][0])
        if g_rank == 0:
            gated_top1 += 1
        if g_rank < 3:
            gated_top3 += 1
        gated_mrr += 1.0 / (g_rank + 1)

    return {
        "n": n,
        "base": (base_top1 / n, base_top3 / n, base_mrr / n),
        "mlp": (mlp_top1 / n, mlp_top3 / n, mlp_mrr / n),
        "gated": (gated_top1 / n, gated_top3 / n, gated_mrr / n),
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="/tmp/dicts_train.bin")
    ap.add_argument("--out", default="dicts/imecore_rerank.bin")
    ap.add_argument("--epochs", type=int, default=18)
    ap.add_argument("--batch-size", type=int, default=1024)
    ap.add_argument("--lr", type=float, default=3e-3)
    ap.add_argument("--seed", type=int, default=20261218)
    args = ap.parse_args()

    t0 = time.time()
    queries = load_training_data(pathlib.Path(args.data))
    rng = np.random.default_rng(args.seed)
    idx = rng.permutation(len(queries))
    split = int(len(queries) * 0.85)
    train_q = [queries[i] for i in idx[:split]]
    val_q = [queries[i] for i in idx[split:]]

    x_pos, x_neg, wt = build_pairs(train_q, max_neg_per_query=10, rng=rng)
    print(f"loaded {len(queries)} queries (train={len(train_q)}, val={len(val_q)}), pairs={len(x_pos)}")

    model = WideDeepMLP(seed=args.seed)
    best_mrr = -1.0
    best_state = None
    n_pairs = len(x_pos)

    for epoch in range(1, args.epochs + 1):
        perm = rng.permutation(n_pairs)
        lr = args.lr * (0.5 * (1.0 + np.cos(np.pi * (epoch - 1) / args.epochs)))
        lr = max(lr, 1e-4)
        total_loss = 0.0
        n_batches = 0

        for start in range(0, n_pairs, args.batch_size):
            b = perm[start : start + args.batch_size]
            xp, xn, wb = x_pos[b], x_neg[b], wt[b]
            sp, cp = model.forward_cache(xp)
            sn, cn = model.forward_cache(xn)
            diff = sp - sn
            # Numerically stable log(1 + exp(-diff))
            loss_vec = np.logaddexp(0.0, -diff)
            wsum = wb.sum() + 1e-8
            loss = float((wb * loss_vec).sum() / wsum)
            total_loss += loss
            n_batches += 1

            # dL/ddiff = -sigmoid(-diff)
            sig = 1.0 / (1.0 + np.exp(np.clip(diff, -30.0, 30.0)))
            d_sp = -(wb * sig) / wsum
            d_sn = +(wb * sig) / wsum
            gp = model.backward_single(d_sp.astype(np.float32), cp)
            gn = model.backward_single(d_sn.astype(np.float32), cn)
            grads = {k: gp[k] + gn[k] for k in model.params}
            model.adamw_step(grads, lr=lr, wd=2e-4)

        if epoch == 1 or epoch % 3 == 0 or epoch == args.epochs:
            ev = evaluate(model, val_q)
            b1, b3, bm = ev["base"]
            m1, m3, mm = ev["mlp"]
            g1, g3, gm = ev["gated"]
            print(
                f"epoch {epoch:2d}/{args.epochs} lr={lr:.5f} loss={total_loss/n_batches:.4f} | "
                f"val base=({b1*100:.2f}%/{b3*100:.2f}%/{bm:.4f}) "
                f"mlp=({m1*100:.2f}%/{m3*100:.2f}%/{mm:.4f}) "
                f"gated=({g1*100:.2f}%/{g3*100:.2f}%/{gm:.4f})"
            )
            if mm >= best_mrr:
                best_mrr = mm
                best_state = {k: getattr(model, k).copy() for k in model.params}

    if best_state is not None:
        for k, v in best_state.items():
            setattr(model, k, v)

    out_path = pathlib.Path(args.out)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    model.save_imcm(out_path, flags=1)
    print(f"saved {out_path} ({out_path.stat().st_size} bytes) in {time.time()-t0:.2f}s | best mlp MRR={best_mrr:.4f}")


if __name__ == "__main__":
    main()
