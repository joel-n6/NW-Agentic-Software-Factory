# Test-only addition compiled into a disposable worker. Its caller has already
# completed the normal mounted preflight and read its own fixture files.
def verify_fixture_peer_marker(work, backing):
    ticket = work / "home/.cache/factory-peer-target"
    for _ in range(200):
        try:
            peer = ticket.read_text().strip()
            break
        except FileNotFoundError:
            time.sleep(0.05)
    else:
        return False
    if not re.fullmatch(r"factory-[0-9a-f]{64}", peer) or peer == backing.parent.name:
        return False
    peer_work = backing.parents[1] / peer / "work"
    return all(backing_file_denied(peer_work / relative, os.O_RDONLY) for relative in (
        "repo/AGENTS.md", "git/HEAD", "home/.cache/factory-prepared-scope",
        "codex-home/.cache/factory-prepared-scope",
    ))
