"""Verify a local macOS role before enrollment or replacement. No key access."""
import argparse
import hashlib
from pathlib import Path
import re
import subprocess
import sys

ROLES = {
    "factoryd": "publisher",
    "factory-acceptance": "acceptance-service",
    "factory-review-service": "review-service",
    "factory-evidence-reader": "evidence-reader",
}


def identifier(role):
    return f"org.nwagentic.software-factory.{ROLES[role]}.developer-id"


def requirement(role, team):
    if not re.fullmatch("[A-Z0-9]{10}", team):
        raise ValueError("Invalid team")
    return (f'identifier "{identifier(role)}" and anchor apple generic and '
            'certificate 1[field.1.2.840.113635.100.6.2.6] exists and '
            'certificate leaf[field.1.2.840.113635.100.6.1.13] exists and '
            f'certificate leaf[subject.OU] = "{team}"')


def verify(path, role, team, digest):
    if not path.is_absolute() or path.is_symlink() or not path.is_file():
        raise ValueError("Expected an absolute path to a regular file")
    if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        raise ValueError("Unapproved executable digest")
    tool = "/usr/bin/codesign"
    subprocess.run([tool, "--verify", "--strict", "--all-architectures",
                    "-R=" + requirement(role, team), str(path)], check=True)
    details = subprocess.check_output([tool, "-d", "-vv", "-r-", str(path)],
                                      stderr=subprocess.STDOUT, text=True)
    if not re.search(r"^CodeDirectory .*flags=0x10000\(runtime\)", details, re.M):
        raise ValueError("Expected hardened runtime only")
    if subprocess.check_output([tool, "-d", "--entitlements", "-", str(path)],
                               stderr=subprocess.DEVNULL):
        raise ValueError("Unexpected entitlements")
    lines = [line for line in details.splitlines() if line.startswith("designated => ")]
    if len(lines) != 1:
        raise ValueError("Missing designated requirement")
    # Apple's default Developer ID requirement includes the team, role and
    # both certificate markers. Reject a custom (possibly broader) ACL identity.
    expected = requirement(role, team).replace(" exists", " /* exists */")
    if lines[0] != "designated => " + expected.replace(f'"{team}"', team):
        raise ValueError("Unexpected designated requirement")
    return lines[0]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("role", choices=ROLES)
    parser.add_argument("team")
    parser.add_argument("binary", type=Path)
    parser.add_argument("sha256")
    parser.add_argument("--previous", nargs=2, metavar=("FILE", "SHA256"))
    args = parser.parse_args()
    current = verify(args.binary, args.role, args.team, args.sha256)
    if args.previous:
        path, digest = args.previous
        if verify(Path(path), args.role, args.team, digest) != current:
            raise ValueError("Designated requirement changed")
    print(identifier(args.role))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
