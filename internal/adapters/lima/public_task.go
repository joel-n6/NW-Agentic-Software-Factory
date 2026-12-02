package lima

import (
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Keep the legacy recipe byte-for-byte so the same binary can reconcile old
// launches. This separately selected variant supplies one reviewed prompt to
// both Codex and its sole local response relay through the root-owned script.
func publicTaskNativeRecipes() (string, string) {
	const prepare = "native_prepare_compiled() {\n"
	const readPrompt = "def unique(pairs):\n"
	if strings.Count(nativeRecipe, prepare) != 1 || strings.Count(nativeResponder, readPrompt) != 1 {
		panic("public task recipe anchors changed")
	}
	shell := strings.Replace(nativeRecipe, prepare, prepare+`  [[ ${public_task_prompt:-} =~ ^[A-Za-z0-9+/=]+$ && ${#public_task_prompt} -le 20000 ]] || return 1
  native_responder=$(printf 'PUBLIC_TASK_PROMPT = "%s"\n%s\n' "$public_task_prompt" "$native_responder")
`, 1)
	responder := strings.Replace(nativeResponder, readPrompt,
		"CLAMP_PROMPT = base64.b64decode(PUBLIC_TASK_PROMPT, validate=True).decode('utf-8')\n\n\n"+readPrompt, 1)
	return shell, responder
}

func PublicTaskNativeProfileSHA256() string {
	shell, responder := publicTaskNativeRecipes()
	return contracts.SHA256([]byte(shell + "\x00" + responder + "\x00public-task-host-gateway-v1"))
}
