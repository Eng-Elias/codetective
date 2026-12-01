import pickle
import subprocess

import pandas as pd

password = "hunter2supersecret"


def run_user_command(cmd):
    # hits: python.security.subprocess-shell-true
    return subprocess.run(cmd, shell=True, capture_output=True)


def load_data(blob):
    # hits: python.security.pickle-deserialize
    return pickle.loads(blob)


def slow_frame(df):
    total = 0
    # hits: python.performance.pandas-iterrows
    for _, row in df.iterrows():
        total += row["x"]
    return total


def read_token():
    # clean: reads from env, no hit
    import os
    return os.environ.get("API_TOKEN", "")
