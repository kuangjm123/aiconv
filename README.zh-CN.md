[English](README.md) | **简体中文**

# aiconv

[![Go Reference](https://pkg.go.dev/badge/github.com/kuangjm123/aiconv.svg)](https://pkg.go.dev/github.com/kuangjm123/aiconv)
[![Go Version](https://img.shields.io/github/go-mod/go-version/kuangjm123/aiconv)](https://github.com/kuangjm123/aiconv/blob/main/go.mod)
![Dependencies](https://img.shields.io/badge/dependencies-stdlib_only-success)

在五种对话协议之间转换请求、回复和流式事件。只做协议转换：不发 HTTP，不选模型，不执行工具。

- OpenAI Chat Completions
- OpenAI Responses
- Anthropic Messages
- Google Gemini `generateContent`
- Ollama `/api/chat` 与 `/api/generate`

所有转换都经过同一个中间表示：源协议解码成 `Turn` 或 `Reply`，再编码成目标协议。五种协议互转只需要五套编解码器，而不是二十条点对点路径。

## 安装

```sh
go get github.com/kuangjm123/aiconv
```

模块路径是 `github.com/kuangjm123/aiconv`。唯一依赖是 Go 标准库，要求 Go 1.26.8 或更高。

## 快速开始

把一个 OpenAI Chat Completions 请求改成 Anthropic Messages：

```go
package main

import (
	"fmt"

	"github.com/kuangjm123/aiconv"
)

func main() {
	body := []byte(`{
		"model": "gpt-4.1",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "content": "hi"}
		]
	}`)

	out, err := aiconv.ConvertRequest(aiconv.Chat, aiconv.Anthropic, body, nil)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(out))
}
```

输出：

```json
{"max_tokens":16384,"messages":[{"content":[{"text":"hi","type":"text"}],"role":"user"}],"model":"gpt-4.1","stream":false,"system":"be brief"}
```

回复用 `ConvertReply`。它接受普通 JSON，也接受已经拼好的 SSE 或 Ollama NDJSON，并统一收成一条目标协议的 JSON：

```go
out, err := aiconv.ConvertReply(aiconv.Chat, aiconv.Anthropic, rawReply, nil)
```

> [!NOTE]
> 请求和回复已经在目标协议里时，只要能够解析，就会原样返回（只去掉首尾空白），该协议独有的未知字段因此不会丢。`ConvertReply` 对 SSE/NDJSON 是例外：即使协议相同，也会收成一条 JSON。

## 能转换什么

| 能力 | 跨协议行为 |
| --- | --- |
| 文本与多轮对话 | 五种协议全部支持 |
| 系统提示 | 统一成 `Instruction`；Chat 的 developer 跨协议时并入 system |
| 图片 | 全部支持；Ollama 只接受裸 base64 |
| 文件（主要是 PDF） | Anthropic、Responses、Gemini 有原生位置；Chat、Ollama 默认写成一行占位说明 |
| 工具调用与结果 | 全部支持；工具参数按目标协议写成字符串或对象 |
| 并行工具开关 | 写 Chat、Responses 和 Anthropic；Gemini、Ollama 没有该字段 |
| 思考 / reasoning | 力度、预算和思考文本按协议映射，签名只回原协议 |
| 网页搜索 | Chat、Responses、Anthropic、Gemini；Ollama 没有 |
| 结构化输出 | 全部支持；Anthropic 的 `json_object` 降级成系统提示里的一句话 |
| 用量与停止原因 | 统一成 `Usage` 和 `stop` / `length` / `tool` / `filter` |
| 流式回复 | SSE（Chat、Responses、Anthropic、Gemini）或 NDJSON（Ollama） |
| 厂商错误 | 识别成 `WireError`，保留类型、代码、HTTP 状态和原始 JSON |

完整的字段映射、用量口径和停止原因见 [DESIGN.md](DESIGN.md)。

## API

| 函数 | 作用 |
| --- | --- |
| `ConvertRequest` | 请求 JSON 转到目标协议 |
| `ConvertReply` | 回复 JSON / SSE / NDJSON 转到目标协议，并收成一条回复 |
| `ConvertStream` | 从 `io.Reader` 读源流，边转边写目标流 |
| `DecodeTurn` / `EncodeTurn` | 请求进出中间表示 `Turn` |
| `DecodeReply` / `EncodeReply` | 回复进出中间表示 `Reply` |
| `Parse` | 解析协议名，大小写不敏感，接受常见别名 |

协议常量：`Chat`、`Responses`、`Anthropic`、`Gemini`、`Ollama`。

别名：`openai`、`openai-chat`、`chat-completions`、`chat.completions`、`openai-responses`、`messages`、`claude`、`google`、`ollama-chat`。

### 选项

`Options` 为零值时按各协议的通常写法编码。

| 选项 | 默认 | 作用 |
| --- | --- | --- |
| `Model` | 保留原值 | 替换跨协议编码时的模型名；同协议直通不生效 |
| `RejectTemperature` | `false` | 去掉 `temperature` 和 `top_p` |
| `Media` | `MediaPlaceholder` | 目标放不下的文件写成占位说明；`MediaError` 改为返回 `RepresentError` |
| `OllamaGenerate` | `false` | 把 Ollama 写成 `/api/generate` 的 `prompt` / `response` 形状，而不是 `/api/chat` |
| `AnthropicReplayThinking` | `false` | 把无签名的 thinking 写进 Anthropic 请求历史；默认丢弃，供 DeepSeek 一类需要回放的端点使用 |

### 错误

- `WireError`：厂商错误对象，不是回复。保留 `Type`、`Code`、`Status` 和原始 `Said` JSON。
- `RepresentError`：目标协议没有位置，且调用方使用 `MediaError` 要求不要用占位文本代替。

## 流式转换

```go
func handle(w http.ResponseWriter, r *http.Request) {
	// 省略鉴权头和请求体的构造
	upstream, err := http.Post(upstreamURL, "application/json", r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer upstream.Body.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	if err := aiconv.ConvertStream(aiconv.Chat, aiconv.Anthropic, upstream.Body, w, nil); err != nil {
		log.Printf("convert stream: %v", err)
	}
}
```

`aiconv` 不负责发送上面的 HTTP 请求，只负责把 `upstream.Body` 的 Chat 流改写成 Anthropic 流。

- Chat、Responses、Anthropic、Gemini 的流是 SSE，Ollama 是 NDJSON。
- Gemini 的 `stream` 在 URL 上，不写进请求体。
- 同协议的流直接 `io.Copy`，不解析。
- 错误出现在内容之前：不写任何字节，返回错误。
- 错误出现在已经写出内容之后：按目标协议写出错误，同时返回错误。
- 模型什么都没说就结束，按空回复返回错误。

## 中间表示

需要改字段或做自定义处理时，可以用低层 API：

```go
turn, err := aiconv.DecodeTurn(aiconv.Chat, body)
if err != nil {
	return err
}

turn.Model = "claude-sonnet-4-5"
turn.Temperature = nil // 有的上游不接受温度和思考同时出现

out, err := aiconv.EncodeTurn(aiconv.Anthropic, turn, nil)
```

- 一次请求是 `Turn`：模型、流标记、`Instruction`、`Message`、工具、工具选择、采样参数、推理、输出格式、网页搜索开关。
- 一条回复是 `Reply`：`Part`、停止原因、`Usage`。
- 对话只由 `user` 和 `assistant` 两种 `Message` 组成；`system` 和 `developer` 是 `Instruction`。
- `Part` 的种类：`text`、`image`、`file`、`tool_call`、`tool_result`、`thinking`、`search`。
- `Usage.Input` 不含缓存，`Output` 含推理，`Prompt()` 返回提示总量。

注意：`EncodeTurn` / `EncodeReply` 总是重新编码；需要原样保留未知字段时请用 `ConvertRequest` / `ConvertReply` 的同协议直通。

## 跨协议会丢掉的信息

中间表示里没有位置的字段不会出现在目标协议中，这是有意的取舍，不报错。常见情况：

- 用量：Chat、Responses、Gemini 的提示总量含缓存读写，Anthropic 的 `input_tokens` 不含；一小时和五分钟缓存的拆分经过不支持它的协议后会合并。Gemini 没有缓存写字段。
- 推理：力度不会换算成编造的 token 预算；Anthropic 只有力度时写 `output_config.effort`。Anthropic 的 `json_object` 没有对应字段，改写成系统提示里的一句“返回 JSON 对象”。
- 角色：Chat 的 developer 跨协议时并入 system；Responses 在第一次 assistant 之后的 developer 变成 user 消息里的 `<system-reminder>`。
- 工具：Anthropic 的工具 ID 编码成可逆的 `mp_<base64url>`；Gemini 的非法函数名加 `_x_` 前缀。Ollama 不能强制指定工具。
- 签名与密封内容：Anthropic 的 thinking 签名、Gemini 的 `thoughtSignature`、Anthropic 的 `redacted_thinking`、Responses 的 `encrypted_content` 只由原协议写回。
- 文件：Chat 和 Ollama 没有文件位，默认写成 `[attachment <类型>]` 说明；当前轮的图片如果目标没有图片位则一律报错。
- 错误：厂商错误的 `type` / `code` / HTTP 状态尽量保留，目标没有对应字段时会被压平。

完整清单见 [DESIGN.md](DESIGN.md)。

## 开发

```sh
go test ./...
go vet ./...
gofmt -l .
```

`live_test.go` 默认跳过，只有配置了对应协议的环境变量才会真正请求上游并保存样本：

| 协议 | 环境变量 |
| --- | --- |
| Chat | `AICONV_CHAT_URL`、`AICONV_CHAT_KEY`、`AICONV_CHAT_MODEL` |
| Responses | `AICONV_RESPONSES_URL`、`AICONV_RESPONSES_KEY`、`AICONV_RESPONSES_MODEL` |
| Anthropic | `AICONV_ANTHROPIC_URL`、`AICONV_ANTHROPIC_KEY`、`AICONV_ANTHROPIC_MODEL` |
| Gemini | `AICONV_GEMINI_URL`、`AICONV_GEMINI_KEY`、`AICONV_GEMINI_MODEL` |
| Ollama | `AICONV_OLLAMA_URL`、`AICONV_OLLAMA_MODEL`（不需要 key） |

没有配置 URL 时使用各协议的默认地址；key 也会回退到 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY` / `GOOGLE_API_KEY`。Ollama 不需要 key，但要显式设置 `AICONV_OLLAMA_URL` 或 `AICONV_OLLAMA_MODEL` 才会运行。

## 文档

- [DESIGN.md](DESIGN.md)：字段对照、角色折叠、工具修复、用量口径、停止原因、流式细节。
- [stream-events.md](stream-events.md)：各协议的流如何收成中间事件。
- [stream-update.md](stream-update.md)：流式转换的实现说明和已知缺口。
