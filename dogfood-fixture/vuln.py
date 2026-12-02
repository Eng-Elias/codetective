import subprocess


def run_user_command(cmd):
    return subprocess.run(cmd, shell=False, check=False)
