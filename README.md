# aiconv

`aiconv` 在五种对话协议之间转换请求和回复：

- OpenAI Chat Completions
- OpenAI Responses
- Anthropic Messages
- Google Gemini `generateContent`
- Ollama `/api/chat` 与 `/api/generate`

它只做协议转换。不发 HTTP，不选模型，不执行工具。

```go
import "github.com/kuangjm123/aiconv"

out, err := aiconv.ConvertRequest(aiconv.Chat, aiconv.Anthropic, body, nil)
```

模块路径是 `github.com/kuangjm123/aiconv`，只使用标准库。

## 入口

| 函数 | 作用 |
| --- | --- |
| `ConvertRequest` | 请求 JSON 转到目标协议 |
| `ConvertReply` | 回复 JSON 转到目标协议。SSE 和 NDJSON 会先收成一条回复 |
| `ConvertStream` | 流式回复转到目标协议的流 |
| `DecodeTurn` / `EncodeTurn` | 请求进出中间表示 `Turn` |
| `DecodeReply` / `EncodeReply` | 回复进出中间表示 `Reply` |
| `Parse` | 协议名，大小写不敏感，接受常见别名 |

协议常量是 `Chat`、`Responses`、`Anthropic`、`Gemini`、`Ollama`。别名包括 `openai`、`claude`、`google`、`ollama-chat`。

## 选项

`Options` 为零值时按各协议的通常写法编码。

- `Model` 只在跨协议编码时替换模型。同一协议且能解析的正文原样返回，不改模型。
- `RejectTemperature` 去掉 `temperature` 和 `top_p`。
- `Media` 默认把目标放不下的文件换成一行说明。`MediaError` 改为返回 `RepresentError`。只有 URL、没有字节的图片发给 Ollama 时同样处理。当前轮的图片如果目标根本没有图片位，一律报错。
- `OllamaGenerate` 把 Ollama 写成 `/api/generate`（`prompt` / `response`）。不设置时写 `/api/chat`。生成接口带不了工具调用和助手轮次。

## 同一协议

能解析的同协议请求原样返回（去掉首尾空白）。未知字段因此保留。同协议的流是字节拷贝。

回复如果是 SSE 或 Ollama 的 NDJSON，即使协议相同也会收成一条 JSON。厂商错误对象返回 `WireError`，不当成回复。

## 流

Chat、Responses、Anthropic、Gemini 的流是 SSE。Ollama 是 NDJSON。Gemini 的 `stream` 在 URL 上，不写进请求体。

错误出现在任何内容之前：什么都不写，返回错误。错误出现在已经写出内容之后：按目标协议把错误写出去，同时返回错误。模型什么都没说就结束，也是错误。

## 会丢掉的信息

换协议时，中间表示没有位置的字段不会出现在目标里。常见的有：

- Chat 和 Responses 的提示总量含缓存读、缓存写；Anthropic 的 `input_tokens` 不含。经 Chat 再写回 Anthropic 时，一小时缓存和五分钟缓存的拆分会合成一笔五分钟缓存。Gemini 没有缓存写字段，解码时写进提示总量，拆不回来。
- 推理力度不会被换算成 token 预算。Anthropic 的 `json_object` 没有对应字段，编码时省略。
- Ollama 不能指定 `tool_choice: none` 以外的强制工具，也不能保留 developer 角色。
- Gemini 没有单独的 tool 停止原因，工具停止写成 `STOP`。Ollama 的过滤停止并进 `stop`。
- Anthropic 的密封思考和 Responses 的 `encrypted_content` 只由原协议写回。Gemini 的 `thoughtSignature` 只在 Gemini 和 Chat 的 `extra_content.google` 之间往返。

字段对照、用量口径和停止原因见 [DESIGN.md](DESIGN.md)。
