package oracle

// The Bestiary of Oracles
// =======================
// All confirmed provider models as of August 2026.
// Each entry records: name, cost, context window, and output ceiling.
// Use the constructors in openai-protocol.go and anthropic.go.

// ─── ANTHROPIC ────────────────────────────────────────────────────────────────
// Rite:     Anthropic Messages API (unique among oracles)
// Sanctum:  https://api.anthropic.com/v1/messages
// Sigil:    x-api-key header
//
// ┌─────────────────────┬────────────┬─────────┬─────────┐
// │ Model               │ Cost/MTok  │ Context │ Output  │
// ├─────────────────────┼────────────┼─────────┼─────────┤
// │ claude-opus-5       │ $5 / $25   │ 1M      │ 128K    │
// │ claude-opus-4-8     │ $5 / $25   │ 1M      │ 128K    │
// │ claude-opus-4-7     │ $5 / $25   │ 1M      │ 128K    │
// │ claude-opus-4-6     │ $5 / $25   │ 1M      │ 128K    │
// │ claude-sonnet-5     │ $3 / $15   │ 1M      │ 128K    │
// │ claude-sonnet-4-6   │ $3 / $15   │ 1M      │ 128K    │
// │ claude-fable-5      │ $10 / $50  │ 1M      │ 128K    │  ← the storyteller
// │ claude-haiku-4-5    │ $1 / $5    │ 200K    │ 64K     │  ← the swift one
// └─────────────────────┴────────────┴─────────┴─────────┘

// ─── OPENAI ───────────────────────────────────────────────────────────────────
// Tongue:   OpenAI Chat Completions (the reference dialect)
// Sanctum:  https://api.openai.com/v1/chat/completions
// Sigil:    Authorization: Bearer
//
// ┌─────────────────────┬────────────┬─────────┬─────────┐
// │ Model               │ Cost/MTok  │ Context │ Output  │
// ├─────────────────────┼────────────┼─────────┼─────────┤
// │ gpt-5.6-sol         │ $5 / $30   │ 1.05M   │ 128K    │  ← the sun, flagship
// │ gpt-5.6-terra       │ $2 / $12   │ 1.05M   │ 128K    │  ← the earth, balanced
// │ gpt-5.6-luna        │ $0.2/$1.2  │ 1.05M   │ 128K    │  ← the moon, economical
// └─────────────────────┴────────────┴─────────┴─────────┘

// ─── DEEPSEEK ─────────────────────────────────────────────────────────────────
// Tongue:   OpenAI-compatible
// Sanctum:  https://api.deepseek.com/chat/completions
// Sigil:    Authorization: Bearer
//
// deepseek-v4-flash    — the quick one, low cost
// deepseek-v4-pro      — the thorough one, highest quality

// ─── KIMI / MOONSHOT ──────────────────────────────────────────────────────────
// Tongue:   OpenAI-compatible
// Sanctum:  https://api.moonshot.cn/v1/chat/completions
// Sigil:    Authorization: Bearer
//
// kimi-k3              — flagship, always-on reasoning, dynamic tools
// kimi-k2.7-code       — the code whisperer
// kimi-k2.6            — general purpose, previous generation

// ─── MINIMAX ──────────────────────────────────────────────────────────────────
// Tongue:   OpenAI-compatible
// Sanctum:  https://api.minimaxi.com/v1/chat/completions
// Sigil:    Authorization: Bearer
//
// MiniMax-M3           — flagship, native multimodal, 1M context
// MiniMax-M2.7         — the predecessor
// MiniMax-M2.5         — ancient, kept for compatibility

// ─── ZHIPU / GLM ─────────────────────────────────────────────────────────────
// Tongue:   OpenAI-compatible
// Sanctum:  https://open.bigmodel.cn/api/paas/v4/chat/completions
// Sigil:    Authorization: Bearer
//
// GLM-5.2              — flagship, 1M context, 128K output
// GLM-5.1              — previous generation
// GLM-5-Turbo          — the swift one
// GLM-4.7              — mid-tier, reliable
// GLM-4.7-Flash        — the free oracle, asks nothing in return
