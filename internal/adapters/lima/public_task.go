package lima

import (
	"strconv"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Keep the legacy recipe byte-for-byte so the same binary can reconcile old
// launches. This separately selected variant supplies one reviewed prompt to
// both Codex and its sole local response relay through the root-owned script.
func publicTaskModelValid(synthetic, funded bool, model string) bool {
	if funded {
		return model == contracts.PublicTaskLunaModel
	}
	return contracts.ValidPublicTaskModel(model) && (synthetic || model == "")
}

func publicTaskNativeRecipes(model string) (string, string) {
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
	if model == contracts.PublicTaskLunaModel {
		if strings.Count(shell, "--model "+contracts.CodexSmokeModel) != 1 ||
			strings.Count(responder, strconv.Quote(contracts.CodexSmokeModel)) != 3 {
			panic("public task model anchors changed")
		}
		shell = strings.Replace(shell, "--model "+contracts.CodexSmokeModel, "--model "+model, 1)
		responder = strings.ReplaceAll(responder, strconv.Quote(contracts.CodexSmokeModel), strconv.Quote(model))
	}
	return shell, responder
}

func PublicTaskNativeProfileSHA256() string {
	return PublicTaskNativeProfileFor("")
}

func PublicTaskNativeProfileFor(model string) string {
	if !contracts.ValidPublicTaskModel(model) {
		return ""
	}
	shell, responder := publicTaskNativeRecipes(model)
	return contracts.SHA256([]byte(shell + "\x00" + responder + "\x00public-task-host-gateway-v1"))
}

// FundedPublicTaskNativeProfileSHA256 pins the priced Luna worker separately
// from synthetic Luna even though both render the same Responses request.
func FundedPublicTaskNativeProfileSHA256() string {
	shell, responder := publicTaskNativeRecipes(contracts.PublicTaskLunaModel)
	return contracts.SHA256([]byte(shell + "\x00" + responder + "\x00funded-public-task-host-gateway-v1"))
}
