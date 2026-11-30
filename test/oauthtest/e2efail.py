"""One line for every failed check, in the format of fail() in test/lib.sh: E2E-FAIL step=oauth check=<script>:<first word of the name>."""
import os, re, sys


def report(fails):
    script = os.path.splitext(os.path.basename(sys.argv[0]))[0]
    for name in dict.fromkeys(fails):
        word = re.sub(r"[^A-Za-z0-9._/-]", "_", (name.split() or ["unknown"])[0])
        print(f"E2E-FAIL step=oauth check={script}:{word}", flush=True)
