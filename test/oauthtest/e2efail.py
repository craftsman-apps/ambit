"""One line for every failed check, in the format of fail() in test/lib.sh: E2E-FAIL step=oauth check=<script>:<the name up to the first colon, at most four words>."""
import os, re, sys


def report(fails):
    script = os.path.splitext(os.path.basename(sys.argv[0]))[0]
    for name in dict.fromkeys(fails):
        words = name.split(":")[0].split()[:4] or ["unknown"]  # "19 discovery bucket: 38 requests ..." -> 19_discovery_bucket
        check = re.sub(r"[^A-Za-z0-9._/-]", "_", "_".join(words))
        print(f"E2E-FAIL step=oauth check={script}:{check}", flush=True)
