# Generates golden prompt outputs from the Python original (harness2/core/prompts.py).
# Run from the repo root:  python internal/prompts/testdata/gen_goldens.py
# Writes one file per case under internal/prompts/testdata/golden/ plus manifest.json.
import dataclasses
import json
import os
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", ".."))
sys.path.insert(0, ROOT)

from harness2.core import prompts as P  # noqa: E402
from harness2.core.spec import BenchPrompts  # noqa: E402
from harness2.substrate.opencode import OPENCODE_SURFACE  # noqa: E402
from harness2.substrate.codex import CODEX_SURFACE  # noqa: E402

OUT = os.path.join(os.path.dirname(__file__), "golden")
os.makedirs(OUT, exist_ok=True)

SURFACES = {"opencode": OPENCODE_SURFACE, "codex": CODEX_SURFACE}

DEFAULT = BenchPrompts(work="reconcile signed amounts in a transaction ledger")

FULL = BenchPrompts(
    work="reconcile signed amounts in a transaction ledger",
    domain_word="accounting",
    inv_levers="INV lever text here.",
    dom_levers="DOM lever text here.",
    yardstick="The workbook balances to the cent and every line is traceable.",
    deliverable_word="workbook",
    domain_guidance="This is a ledger reconciliation task.",
    selection_checks="Totals must match the ledger.",
    selection_lead="Deliver the workbook at out/recon.xlsx.",
    selection_conformance="full",
    prompt_pack="adapt",
)

VALUE_ONLY = BenchPrompts(
    work="reconcile signed amounts in a transaction ledger",
    domain_word="accounting",
    deliverable_word="workbook",
    selection_lead="Deliver the workbook at out/recon.xlsx.",
    selection_conformance="value_only",
    prompt_pack="adapt",
)

OTHER_CONF = BenchPrompts(
    work="reconcile signed amounts in a transaction ledger",
    deliverable_word="workbook",
    selection_conformance="other",
    prompt_pack="adapt",
)

TTS_DEFAULT = BenchPrompts(
    work="reconcile signed amounts in a transaction ledger",
    prompt_pack="tts",
)

TTS_FULL = BenchPrompts(
    work="reconcile signed amounts in a transaction ledger",
    domain_word="accounting",
    inv_levers="INV lever text here.",
    dom_levers="DOM lever text here.",
    yardstick="The workbook balances to the cent and every line is traceable.",
    deliverable_word="workbook",
    domain_guidance="This is a ledger reconciliation task.",
    selection_checks="Totals must match the ledger.",
    selection_lead="Deliver the workbook at out/recon.xlsx.",
    selection_conformance="full",
    prompt_pack="tts",
)

BPS = {
    "default": DEFAULT,
    "full": FULL,
    "value_only": VALUE_ONLY,
    "other_conf": OTHER_CONF,
    "tts_default": TTS_DEFAULT,
    "tts_full": TTS_FULL,
}

manifest = []


def add(name, fn):
    text = fn()
    with open(os.path.join(OUT, name + ".txt"), "w", encoding="utf-8", newline="") as f:
        f.write(text)
    manifest.append(name)


for bpname, bp in BPS.items():
    for sname, surf in SURFACES.items():
        for dim in ("INV", "DOM"):
            add(f"propose.{bpname}.{sname}.{dim}.k1", lambda bp=bp, surf=surf, dim=dim: P.propose(bp, dim, surf))
            add(
                f"propose.{bpname}.{sname}.{dim}.k2.i2",
                lambda bp=bp, surf=surf, dim=dim: P.propose(bp, dim, surf, k=2, index=2),
            )
            add(
                f"propose.{bpname}.{sname}.{dim}.k2.i1.round1",
                lambda bp=bp, surf=surf, dim=dim: P.propose(bp, dim, surf, k=2, index=1, round_t=1),
            )
            add(
                f"propose.{bpname}.{sname}.{dim}.k1.round2",
                lambda bp=bp, surf=surf, dim=dim: P.propose(bp, dim, surf, k=1, index=1, round_t=2),
            )
        # string surface name is equivalent to the SurfaceSpec
        add(f"propose.{bpname}.{sname}.INV.byname", lambda bp=bp, sname=sname: P.propose(bp, "INV", sname))
        for k in (1, 2):
            add(f"aggregate.{bpname}.{sname}.k{k}", lambda bp=bp, surf=surf, k=k: P.aggregate(bp, surf, k=k, index=1))
        add(f"compose.{bpname}.{sname}.t1k2", lambda bp=bp, surf=surf: P.compose_round(bp, surf, t=1, k=2))
        add(f"compose.{bpname}.{sname}.t2k2", lambda bp=bp, surf=surf: P.compose_round(bp, surf, t=2, k=2))
        add(f"compose.{bpname}.{sname}.t3k2", lambda bp=bp, surf=surf: P.compose_round(bp, surf, t=3, k=2))
        add(f"compose.{bpname}.{sname}.t1k1", lambda bp=bp, surf=surf: P.compose_round(bp, surf, t=1, k=1))
    for n in (1, 3):
        for pool in ("mixed", "finals"):
            add(
                f"select.{bpname}.n{n}.{pool}",
                lambda bp=bp, n=n, pool=pool: P.select(bp, n, pool_kind=pool),
            )
            add(
                f"select.{bpname}.n{n}.{pool}.assets",
                lambda bp=bp, n=n, pool=pool: P.select(
                    bp,
                    n,
                    pool_kind=pool,
                    assets_note="    context/candidates/c1/  rendered evidence\n",
                ),
            )
    add(f"experience.{bpname}", lambda bp=bp: P.experience(bp))
    add(f"checks.{bpname}", lambda bp=bp: P._checks(bp))

# Error cases: message text only.
errors = {
    "unknown_dim": lambda: P.propose(DEFAULT, "XYZ", "opencode"),
    "unknown_surface": lambda: P.propose(DEFAULT, "INV", "nope"),
    "unknown_surface_spec": lambda: P.propose(
        DEFAULT, "INV", dataclasses.replace(OPENCODE_SURFACE, name="nope")
    ),
    "unknown_pool": lambda: P.select(DEFAULT, 2, pool_kind="nope"),
}
err_out = {}
for name, fn in errors.items():
    try:
        fn()
        err_out[name] = None
    except ValueError as e:
        err_out[name] = str(e)
with open(os.path.join(OUT, "errors.json"), "w", encoding="utf-8", newline="") as f:
    json.dump(err_out, f, indent=2, sort_keys=True)
    f.write("\n")

with open(os.path.join(OUT, "manifest.json"), "w", encoding="utf-8", newline="") as f:
    json.dump(sorted(manifest), f, indent=2)
    f.write("\n")

print(f"wrote {len(manifest)} goldens + errors.json to {OUT}")
