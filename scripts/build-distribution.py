"""Build the local, reproducible Darwin arm64 factory distribution."""

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import shutil
import stat
import subprocess
import sys
import tarfile
from tempfile import TemporaryDirectory

REPO = Path(__file__).resolve().parents[1]
MODULE = "github.com/joel-n6/NW-Agentic-Software-Factory"
GO_VERSION = "go1.27.5"
ARCHIVE = "nw-agentic-software-factory-darwin-arm64.tar.gz"
PROGRAMS = ("factory", "factoryd", "factory-worker", "factory-beads", "factory-spend-authz")
LICENSE_TOOL = "github.com/google/go-licenses/v2"
LICENSE_VERSION = "v2.0.1"
LICENSE_SUM = "h1:ti+9bi5o7DKbeeg5eBb/uZTgsaPNoJaLCh93cRcXsW8="
LICENSE_NAME = re.compile(r"(license|licence|copying|notice)([-.][a-z0-9_.-]+)?", re.I)
PATH_PART = re.compile(r"[A-Za-z0-9_.-]+")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def command(argv, directory, env, *, capture=False):
    return subprocess.run(argv, cwd=directory, env=env, check=True,
                          stdout=subprocess.PIPE if capture else None).stdout


def directory(path):
    require(path.is_absolute() and path == path.resolve(strict=True) and path.is_dir(),
            "use an existing canonical absolute directory")
    return path


def executable(name):
    path = shutil.which(name)
    require(path is not None, f"{name} must be available on PATH")
    return Path(path).resolve(strict=True)


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def git(tool, path, env, *args):
    return command([tool, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", *args],
                   path, env, capture=True)


def check_source(tool, path, env, revision):
    require(git(tool, path, env, "rev-parse", "--show-toplevel").decode().strip() == str(path),
            "build from the factory source root")
    require(git(tool, path, env, "rev-parse", "--verify", "HEAD^{commit}").decode().strip() == revision,
            "revision must be the complete current HEAD commit")
    flags = git(tool, path, env, "ls-files", "-v", "-z").split(b"\0")
    require(all(entry.startswith(b"H ") for entry in flags if entry),
            "use a full checkout without hidden or unmerged index entries")
    require(not git(tool, path, env, "status", "--porcelain=v1", "--untracked-files=all",
                    "--ignored=matching", "--ignore-submodules=none"),
            "use a pristine checkout without modified, untracked, or ignored files")


def checkout_revision(tool, repo, env, source, revision):
    # Go derives the module version from reachable Git tags. Fetch just the
    # reviewed history without configuring an upstream or copying local refs.
    fmt = git(tool, repo, env, "rev-parse", "--show-object-format").decode().strip()
    git(tool, repo, env, "init", "--quiet", "--object-format=" + fmt, str(source))
    git(tool, source, env, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", str(repo), revision)
    git(tool, source, env, "checkout", "--quiet", "--detach", revision)
    require(not git(tool, source, env, "for-each-ref") and not git(tool, source, env, "remote"),
            "unexpected references in distribution checkout")
    check_source(tool, source, env, revision)


def build_info(go, path, env, binary):
    return json.loads(command([go, "version", "-m", "-json", binary], path, env, capture=True))


def package_info(go, source, env, bin_root, revision):
    modules = set()
    expected = {"GOOS": "darwin", "GOARCH": "arm64", "GOARM64": "v8.0", "CGO_ENABLED": "0",
                "-trimpath": "true", "vcs": "git", "vcs.revision": revision, "vcs.modified": "false"}
    for name in PROGRAMS:
        info = build_info(go, source, env, bin_root / name)
        settings = {setting["Key"]: setting["Value"] for setting in info["Settings"]}
        require(info["GoVersion"] == GO_VERSION and info["Path"] == f"{MODULE}/cmd/{name}"
                and all(settings.get(key) == value for key, value in expected.items()),
                f"{name} does not match the pinned build")
        dependencies = info.get("Deps") or []
        require(all(dep.get("Sum") and not dep.get("Replace") for dep in dependencies),
                f"{name} carries an unpinned dependency")
        modules.update(dep["Path"] for dep in dependencies)
    return modules


def license_text(path):
    require(stat.S_ISREG(path.lstat().st_mode), "use a regular license text file")
    contents = path.read_bytes()
    require(contents and b"\0" not in contents and contents.decode("utf-8").strip(),
            "license input is not plain UTF-8 text")
    return path


def license_files(go, source, env, scratch, goroot, packages, modules):
    tool_source = scratch / "license-tool"
    tool_source.mkdir()
    (tool_source / "go.mod").write_text(
        f"module factory-release-tools\n\ngo {GO_VERSION[2:]}\n\nrequire {LICENSE_TOOL} {LICENSE_VERSION}\n",
        encoding="utf-8")
    tool = scratch / "go-licenses"
    command([go, "build", "-trimpath", "-buildvcs=false", "-mod=mod", "-o", tool, LICENSE_TOOL],
            tool_source, env)
    info = build_info(go, source, env, tool)
    require(info["Path"] == LICENSE_TOOL and info["Main"] == {
        "Path": LICENSE_TOOL, "Version": LICENSE_VERSION, "Sum": LICENSE_SUM},
        "license extractor does not match the pinned module")
    output = scratch / "licenses"
    command([tool, "save", "--save_path", output, *packages], source, {**env, "GOROOT": str(goroot)})
    require(output.is_dir(), "license extractor produced no dependency notices")
    licenses = {}
    for path in sorted(output.rglob("*")):
        name = path.relative_to(output).as_posix()
        mode = path.lstat().st_mode
        require(all(part not in (".", "..") and PATH_PART.fullmatch(part) for part in name.split("/")),
                "license extractor produced an unsupported path")
        if stat.S_ISDIR(mode):
            continue
        require(stat.S_ISREG(mode) and LICENSE_NAME.fullmatch(path.name),
                "license extractor produced an unexpected file")
        if not name.startswith(MODULE + "/"):
            licenses[name] = license_text(path)
    for module in modules:
        require(any(name.startswith(module + "/") and not Path(name).name.lower().startswith("notice")
                    for name in licenses), f"missing linked dependency license for {module}")
    # Some toolchain packages place LICENSE next to libexec, rather than under GOROOT.
    go_license = goroot / "LICENSE"
    if not go_license.is_file() and goroot.name == "libexec":
        go_license = goroot.parent / "LICENSE"
    require(go_license.is_file(), "use a complete Go toolchain with its distribution LICENSE")
    licenses["go/LICENSE"] = license_text(go_license)
    # The Go build metadata omits modules vendored into the standard library.
    standard = command([go, "list", "-deps", "-f", "{{if .Standard}}{{.ImportPath}}{{end}}", *packages],
                       source, env, capture=True).decode().splitlines()
    for name in standard:
        if name.startswith("vendor/"):
            for parent in (Path(name), *Path(name).parents):
                path = goroot / "src" / parent / "LICENSE"
                if path.is_file():
                    licenses[(Path("go") / parent / "LICENSE").as_posix()] = license_text(path)
                    break
                require(parent.name != "vendor", f"missing Go distribution license for {name}")
    return {f"licenses/{name}": path for name, path in licenses.items()}


def archive_payload(path, files):
    sums = "".join(f"{digest(file)}  {name}\n" for name, file in sorted(files.items())).encode()
    names = sorted((*files, "SHA256SUMS"))
    folders = {str(parent) for name in names for parent in Path(name).parents if str(parent) != "."}
    with path.open("xb") as stream, gzip.GzipFile(
        filename="", mode="wb", fileobj=stream, mtime=0, compresslevel=6,
    ) as zipped:
        with tarfile.open(mode="w|", fileobj=zipped, format=tarfile.USTAR_FORMAT) as archive:
            for name in sorted(folders):
                entry = tarfile.TarInfo(name)
                entry.type = tarfile.DIRTYPE
                entry.mode = 0o755
                archive.addfile(entry)
            for name in names:
                entry = tarfile.TarInfo(name)
                entry.mode = 0o755 if name.startswith("bin/") else 0o644
                if name == "SHA256SUMS":
                    entry.size = len(sums)
                    archive.addfile(entry, io.BytesIO(sums))
                else:
                    with files[name].open("rb") as contents:
                        entry.size = os.fstat(contents.fileno()).st_size
                        archive.addfile(entry, contents)


def build(revision, out, modules):
    require(platform.system() == "Darwin" and platform.machine() == "arm64",
            "this distribution requires a native macOS arm64 build host")
    go, git_tool = executable("go"), executable("git")
    parent, modules = directory(out.parent), directory(modules)
    require(not os.path.lexists(out) and out.name not in ("", ".", ".."), "output directory must be new")
    require(not any((ancestor / ".git").exists() for ancestor in (parent, *parent.parents)),
            "output must be outside Git checkouts")
    env = {"PATH": os.pathsep.join(dict.fromkeys((str(go.parent), str(git_tool.parent), "/usr/bin", "/bin"))),
           "LC_ALL": "C", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
           "GIT_NO_REPLACE_OBJECTS": "1", "GIT_TERMINAL_PROMPT": "0", "GIT_OPTIONAL_LOCKS": "0",
           "GOENV": "off", "GOWORK": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off",
           "GOTELEMETRY": "off", "GOVCS": "*:off", "GOOS": "darwin", "GOARCH": "arm64", "GOARM64": "v8.0",
           "CGO_ENABLED": "0", "GOMODCACHE": str(modules), "GOFLAGS": "-mod=readonly"}
    with TemporaryDirectory(prefix=".factory-build-", dir=parent) as temporary:
        scratch = Path(temporary)
        for name, key in (("home", "HOME"), ("gopath", "GOPATH"), ("cache", "GOCACHE"), ("tmp", "TMPDIR")):
            path = scratch / name
            path.mkdir(mode=0o700)
            env[key] = str(path)
        require(command([go, "version"], REPO, env, capture=True).strip() ==
                f"go version {GO_VERSION} darwin/arm64".encode(), f"use pinned {GO_VERSION} darwin/arm64")
        goroot = Path(command([go, "env", "GOROOT"], REPO, env, capture=True).decode().strip())
        check_source(git_tool, REPO, env, revision)
        source = scratch / "source"
        checkout_revision(git_tool, REPO, env, source, revision)
        bin_root = scratch / "bin"
        bin_root.mkdir()
        packages = [f"./cmd/{name}" for name in PROGRAMS]
        command([go, "mod", "verify"], source, env)
        command([go, "build", "-trimpath", "-buildvcs=true", "-mod=readonly", "-o", f"{bin_root}/",
                 *packages], source, env)
        linked = package_info(go, source, env, bin_root, revision)
        licenses = license_files(go, source, env, scratch, goroot, packages, linked)
        check_source(git_tool, source, env, revision)
        check_source(git_tool, REPO, env, revision)
        marker = scratch / "REVISION"
        marker.write_text(revision + "\n", encoding="ascii")
        files = {f"bin/{name}": bin_root / name for name in PROGRAMS}
        files.update({"LICENSE": license_text(source / "LICENSE"), "NOTICE": license_text(source / "NOTICE"),
                      "REVISION": marker, **licenses})
        archive = scratch / ARCHIVE
        archive_payload(archive, files)
        checksum = scratch / f"{ARCHIVE}.sha256"
        checksum.write_text(f"{digest(archive)}  {ARCHIVE}\n", encoding="ascii")
        out.mkdir(mode=0o700)
        for artifact in (archive, checksum):
            os.link(artifact, out / artifact.name)
    print(out / ARCHIVE)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--revision", required=True, help="full commit ID of the clean source checkout")
    parser.add_argument("--out", type=Path, required=True, help="new absolute output directory outside Git checkouts")
    parser.add_argument("--mod-cache", type=Path, required=True, help="canonical populated offline Go module cache")
    args = parser.parse_args()
    try:
        build(args.revision, args.out, args.mod_cache)
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()
