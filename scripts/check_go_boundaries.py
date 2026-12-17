"""Check direct imports at the established Go package boundaries."""

import subprocess
import sys


MODULE = "github.com/joel-n6/NW-Agentic-Software-Factory"
CONTRACTS = f"{MODULE}/internal/contracts"
WORKFLOWS = f"{MODULE}/internal/workflows"
CONTEXT = f"{MODULE}/internal/context"
PROFILES = f"{MODULE}/internal/profiles"
POLICY = f"{MODULE}/internal/policy"
LAUNCH_POLICY = f"{MODULE}/internal/control/launchpolicy"
JSONINPUT = f"{MODULE}/internal/jsoninput"
GITHUB = f"{MODULE}/internal/adapters/github"
BEADS = f"{MODULE}/internal/adapters/beads"
BROKER = f"{MODULE}/internal/adapters/broker"
SUBSCRIPTION = f"{MODULE}/internal/adapters/subscription"
WORKER = f"{MODULE}/internal/worker"
CANDIDATE = f"{MODULE}/internal/candidate"
LIMA = f"{MODULE}/internal/adapters/lima"
SPEND = f"{MODULE}/internal/spend"
OPERATOR = f"{MODULE}/internal/operator"
DASHBOARD = f"{MODULE}/internal/dashboard"
PROVIDER_CONFIG = f"{MODULE}/internal/providerconfig"
REVIEW_EVIDENCE = f"{MODULE}/internal/reviewevidence"

# Explicit allowlists prevent an accidental dependency on an SDK, process,
# filesystem, or networking package. Time types and durations are allowed.
# Workflow code reads the logical clock and creates timers through the SDK.
CONTRACT_IMPORTS = frozenset({
    "bytes", "crypto/sha256", "encoding/hex", "encoding/json", "errors", "fmt",
    "net/url", "regexp", "slices", "strings", "time", "unicode", "unicode/utf8",
})
WORKFLOW_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS,
    "go.temporal.io/api/enums/v1",
    "go.temporal.io/sdk/temporal",
    "go.temporal.io/sdk/workflow",
}
CONTEXT_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, "cmp", "context", "io/fs", "os", "os/exec",
    "path/filepath", "strconv",
}
PROFILES_IMPORTS = CONTRACT_IMPORTS | {
    CONTEXT, CONTRACTS, JSONINPUT, "cmp", "context", "io", "io/fs", "os", "path/filepath", "syscall",
}
POLICY_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, "context", "embed", "github.com/open-policy-agent/opa/v1/ast",
    "github.com/open-policy-agent/opa/v1/rego",
}
JSONINPUT_IMPORTS = CONTRACT_IMPORTS | {CONTRACTS, "io", "os", "golang.org/x/sys/unix"}
BEADS_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, "context", "encoding/json/jsontext", "encoding/json/v2",
    "io", "os", "os/exec", "path/filepath", "reflect", "runtime", "strconv",
}
WORKER_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, "context", "crypto/rand", "io", "os",
    "path/filepath", "syscall", "golang.org/x/sys/unix",
}
CANDIDATE_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, "context", "crypto/rand", "io", "io/fs", "os", "os/exec", "path/filepath",
    "strconv", "syscall", "golang.org/x/sys/unix",
}
LIMA_IMPORTS = CONTRACT_IMPORTS | {
    BROKER, CONTRACTS, JSONINPUT, "context", "embed", "encoding/base64", "io", "os", "os/exec",
    "path/filepath", "runtime", "strconv", "syscall",
}
BROKER_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, OPERATOR, "context", "io", "net", "net/http", "os", "os/exec", "os/user", "path/filepath", "runtime",
    "strconv", "syscall", "golang.org/x/sys/unix",
}
SPEND_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, WORKER, "context", "crypto/rand", "crypto/subtle", "encoding/base64",
    "encoding/json/jsontext", "io", "io/fs", "mime", "net/http", "os", "path/filepath", "sync", "syscall", "golang.org/x/sys/unix",
}
OPERATOR_IMPORTS = CONTRACT_IMPORTS | {
    CONTRACTS, JSONINPUT, "context", "io", "net", "net/http", "os", "path/filepath",
    "runtime", "syscall", "golang.org/x/sys/unix",
}
DASHBOARD_IMPORTS = CONTRACT_IMPORTS | {
    BROKER, CONTRACTS, OPERATOR, PROVIDER_CONFIG, GITHUB, JSONINPUT, SUBSCRIPTION, "context", "crypto/rand",
    "crypto/subtle", "embed", "encoding/base64", "io", "mime", "net", "net/http",
    "path/filepath", "strconv", "sync",
}
PROVIDER_CONFIG_IMPORTS = CONTRACT_IMPORTS | {
    BROKER, CONTRACTS, GITHUB, JSONINPUT, REVIEW_EVIDENCE, "context", "crypto/ed25519", "crypto/rand",
    "encoding/base64", "io", "os", "path/filepath",
    "syscall", "time/tzdata", "golang.org/x/sys/unix",
}


def allowed_imports(package):
    if package == DASHBOARD:
        return DASHBOARD_IMPORTS
    if package == MODULE + "/internal/appsign":
        return CONTRACT_IMPORTS | {CONTRACTS, "io", "encoding/base64", "C", "unsafe"}
    if package == PROVIDER_CONFIG:
        return PROVIDER_CONFIG_IMPORTS
    if package == REVIEW_EVIDENCE:
        return CONTRACT_IMPORTS | {
            CONTRACTS, "encoding/json/jsontext", "encoding/json/v2", "io",
            JSONINPUT, "crypto/ed25519", "encoding/base64", "os", "path/filepath", "syscall", "golang.org/x/sys/unix",
        }
    if package == BROKER:
        return BROKER_IMPORTS
    if package == SUBSCRIPTION:
        # Vendor sign-in runs a fixed harness command. It has no network,
        # broker, settings, or contract dependency. strconv formats the
        # guardian's process group for the membership check.
        return CONTRACT_IMPORTS | {"context", "io", "os", "os/exec", "path/filepath", "runtime", "strconv", "sync", "syscall"}
    if package == OPERATOR or package.startswith(f"{OPERATOR}/"):
        return OPERATOR_IMPORTS
    if package == LAUNCH_POLICY:
        return {CONTRACTS, LIMA, POLICY, PROFILES, "context", "io", "os", "path/filepath", "syscall", "time"}
    if package == CONTRACTS or package.startswith(f"{CONTRACTS}/"):
        return CONTRACT_IMPORTS | {"crypto/ed25519", "encoding/base64"}
    if package == WORKFLOWS or package.startswith(f"{WORKFLOWS}/"):
        return WORKFLOW_IMPORTS
    if package == CONTEXT or package.startswith(f"{CONTEXT}/"):
        return CONTEXT_IMPORTS
    if package == PROFILES or package.startswith(f"{PROFILES}/"):
        return PROFILES_IMPORTS
    if package == POLICY or package.startswith(f"{POLICY}/"):
        return POLICY_IMPORTS
    if package == JSONINPUT or package.startswith(f"{JSONINPUT}/"):
        return JSONINPUT_IMPORTS
    if package == GITHUB or package.startswith(f"{GITHUB}/"):
        return CONTRACT_IMPORTS | {
            CONTRACTS, "archive/tar", "bufio", "compress/gzip", "context", "encoding/base64", "encoding/json/jsontext", "encoding/json/v2",
            "io", "io/fs", "net/http", "os", "os/exec", "path/filepath", "reflect", "strconv", "sync", "syscall", "golang.org/x/sys/unix",
        }
    if package == BEADS or package.startswith(f"{BEADS}/"):
        return BEADS_IMPORTS
    if package == WORKER or package.startswith(f"{WORKER}/"):
        return WORKER_IMPORTS
    if package == CANDIDATE or package.startswith(f"{CANDIDATE}/"):
        return CANDIDATE_IMPORTS
    if package == LIMA or package.startswith(f"{LIMA}/"):
        return LIMA_IMPORTS
    if package == f"{SPEND}/apfs":
        return {"C", "fmt", "os", "runtime", CONTRACTS}
    if package == SPEND:
        return SPEND_IMPORTS | {f"{SPEND}/apfs"}
    if package.startswith(f"{SPEND}/"):
        return SPEND_IMPORTS
    return None


def main():
    # go list applies the platform's build constraints and resolves import paths.
    # Inspect production imports so SDK replay and filesystem fixtures can live
    # alongside the packages they test.
    imports_format = '{{.ImportPath}}{{range .Imports}}{{printf "\\t%s" .}}{{end}}'
    listing = subprocess.run(
        ["go", "list", "-f", imports_format, "./internal/..."],
        stdout=subprocess.PIPE,
        text=True,
    )
    if listing.returncode:
        return listing.returncode
    checked = set()
    failures = []
    for line in listing.stdout.splitlines():
        package, *imports = line.split("\t")
        allowed = allowed_imports(package)
        if allowed is not None:
            checked.add(package)
            failures.extend(f"{package} imports {path}" for path in imports if path not in allowed)
    failures.extend(f"Required package was not checked: {package}" for package in {CONTRACTS, WORKFLOWS, CONTEXT, JSONINPUT, BEADS, BROKER, SUBSCRIPTION, WORKER, LIMA, PROFILES, POLICY, LAUNCH_POLICY, DASHBOARD, PROVIDER_CONFIG, REVIEW_EVIDENCE} - checked)
    if failures:
        print("Go import boundary errors:", *sorted(failures), sep="\n", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
