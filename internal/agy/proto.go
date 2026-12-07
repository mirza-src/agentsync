package agy

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mirza-src/agentsync/internal/model"
)

const (
	StepTypeUserInput       = 14
	StepTypePlannerResponse = 15
	StepTypeToolExecution   = 132
	StepStatusDone          = 3
	StepSourceModel         = 2
	StepSourceUserExplicit  = 4
)

func encodeTimestamp(t time.Time) []byte {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(t.Unix()))
	if ns := t.Nanosecond(); ns > 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(ns))
	}
	return b
}

func decodeTimestamp(b []byte) time.Time {
	var sec, nsec int64
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return time.Time{}
			}
			sec = int64(v)
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return time.Time{}
			}
			nsec = int64(v)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return time.Time{}
			}
			b = b[m:]
		}
	}
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, nsec).UTC()
}

func appendBytesField(b []byte, num protowire.Number, val []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, val)
}

func appendStringField(b []byte, num protowire.Number, val string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, val)
}

func appendVarintField(b []byte, num protowire.Number, val uint64) []byte {
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, val)
}

func encodeWorkspaceInfo(uri string) []byte {
	var b []byte
	b = appendStringField(b, 1, uri)
	b = appendBytesField(b, 3, nil)
	return b
}

func encodeTrajectoryMetadata(cascadeID, workspaceURI string, createdAt time.Time) []byte {
	var b []byte
	b = appendBytesField(b, 1, encodeWorkspaceInfo(workspaceURI))
	b = appendBytesField(b, 2, encodeTimestamp(createdAt))
	b = appendStringField(b, 3, uuid.NewString())
	b = appendStringField(b, 6, cascadeID)
	b = appendStringField(b, 7, workspaceURI)
	b = appendStringField(b, 18, "default-cli-project")
	b = appendVarintField(b, 25, 1)
	return b
}

func encodeStepMetadata(trajectoryID, cascadeID, turnUUID string, stepIdx, turnIdx int, source uint64, ts time.Time) []byte {
	if turnUUID == "" {
		turnUUID = uuid.NewString()
	}
	tsBytes := encodeTimestamp(ts)

	var trajRef []byte
	trajRef = appendStringField(trajRef, 1, trajectoryID)
	if stepIdx > 0 {
		trajRef = appendVarintField(trajRef, 2, uint64(stepIdx))
	}
	if turnIdx > 0 {
		trajRef = appendVarintField(trajRef, 3, uint64(turnIdx))
	}
	trajRef = appendStringField(trajRef, 4, cascadeID)

	var statusEntry []byte
	statusEntry = appendVarintField(statusEntry, 1, StepStatusDone)
	statusEntry = appendBytesField(statusEntry, 2, tsBytes)

	var statusTransitions []byte
	statusTransitions = appendBytesField(statusTransitions, 1, statusEntry)

	var b []byte
	b = appendBytesField(b, 1, tsBytes)
	b = appendVarintField(b, 3, source)
	if source == StepSourceModel {
		b = appendBytesField(b, 7, tsBytes)
		b = appendBytesField(b, 8, tsBytes)
		b = appendBytesField(b, 32, tsBytes)
	}
	b = appendStringField(b, 12, turnUUID)
	b = appendBytesField(b, 20, trajRef)
	b = appendBytesField(b, 26, statusTransitions)
	return b
}

func encodeUserInputStep(meta []byte, text string) []byte {
	var item []byte
	item = appendStringField(item, 1, text)

	var userInput []byte
	userInput = appendStringField(userInput, 2, text)
	userInput = appendBytesField(userInput, 3, item)
	userInput = appendBytesField(userInput, 4, nil)

	var b []byte
	b = appendVarintField(b, 1, StepTypeUserInput)
	b = appendVarintField(b, 4, StepStatusDone)
	b = appendBytesField(b, 5, meta)
	b = appendBytesField(b, 19, userInput)
	return b
}

func encodePlannerResponseStep(meta []byte, text, thinking string) []byte {
	var resp []byte
	resp = appendStringField(resp, 1, text)
	if thinking != "" {
		resp = appendStringField(resp, 3, thinking)
	}
	resp = appendStringField(resp, 8, text)
	resp = appendVarintField(resp, 12, 2)

	var b []byte
	b = appendVarintField(b, 1, StepTypePlannerResponse)
	b = appendVarintField(b, 4, StepStatusDone)
	b = appendBytesField(b, 5, meta)
	b = appendBytesField(b, 20, resp)
	return b
}

func encodeRawSummary(title, trajectoryID, cascadeID, workspaceURI string, stepCount, lastUserIdx int, createdAt, updatedAt, lastUserAt time.Time, metaBlob []byte) []byte {
	var titleMsg []byte
	titleMsg = appendStringField(titleMsg, 1, title)

	var b []byte
	b = appendStringField(b, 1, title)
	b = appendVarintField(b, 2, uint64(stepCount))
	b = appendBytesField(b, 3, encodeTimestamp(updatedAt))
	b = appendStringField(b, 4, trajectoryID)
	b = appendVarintField(b, 5, 2) // IDLE
	b = appendBytesField(b, 7, encodeTimestamp(createdAt))
	b = appendBytesField(b, 9, encodeWorkspaceInfo(workspaceURI))
	b = appendBytesField(b, 10, encodeTimestamp(lastUserAt))
	b = appendBytesField(b, 15, titleMsg)
	if lastUserIdx >= 0 {
		b = appendVarintField(b, 16, uint64(lastUserIdx))
	}
	if len(metaBlob) > 0 {
		b = appendBytesField(b, 17, metaBlob)
	}
	b = appendVarintField(b, 21, 1)
	b = appendVarintField(b, 22, 4)
	b = appendVarintField(b, 26, 1)
	b = appendVarintField(b, 28, 4)
	return b
}

// rewriteTrajectoryMetadataWorkspace rewrites workspace URIs in trajectory_metadata_blob
// while preserving all other fields verbatim.
func rewriteTrajectoryMetadataWorkspace(blob []byte, newURI string) []byte {
	var out []byte
	b := blob
	sawField1 := false
	sawField7 := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return blob
		}
		fieldStart := b
		b = b[n:]
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return blob
		}
		rawField := fieldStart[:n+m]
		val := b[:m]
		b = b[m:]

		switch {
		case num == 1 && typ == protowire.BytesType:
			sub, _ := protowire.ConsumeBytes(val)
			rewrittenSub := rewriteField1String(sub, newURI)
			out = appendBytesField(out, 1, rewrittenSub)
			sawField1 = true
		case num == 7 && typ == protowire.BytesType:
			out = appendStringField(out, 7, newURI)
			sawField7 = true
		default:
			out = append(out, rawField...)
		}
	}
	if !sawField1 {
		out = appendBytesField(out, 1, encodeWorkspaceInfo(newURI))
	}
	if !sawField7 {
		out = appendStringField(out, 7, newURI)
	}
	return out
}

// rewriteRawSummaryWorkspace rewrites workspace URIs in conversation_summaries.raw_summary
// while preserving all other fields verbatim.
func rewriteRawSummaryWorkspace(blob []byte, newURI string) []byte {
	if len(blob) == 0 {
		return blob
	}
	var out []byte
	b := blob
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return blob
		}
		fieldStart := b
		b = b[n:]
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return blob
		}
		rawField := fieldStart[:n+m]
		val := b[:m]
		b = b[m:]

		switch {
		case num == 9 && typ == protowire.BytesType:
			sub, _ := protowire.ConsumeBytes(val)
			out = appendBytesField(out, 9, rewriteField1String(sub, newURI))
		case num == 17 && typ == protowire.BytesType:
			sub, _ := protowire.ConsumeBytes(val)
			out = appendBytesField(out, 17, rewriteTrajectoryMetadataWorkspace(sub, newURI))
		default:
			out = append(out, rawField...)
		}
	}
	return out
}

func rewriteField1String(blob []byte, newVal string) []byte {
	var out []byte
	b := blob
	saw := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return blob
		}
		fieldStart := b
		b = b[n:]
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return blob
		}
		rawField := fieldStart[:n+m]
		b = b[m:]
		if num == 1 && typ == protowire.BytesType {
			out = appendStringField(out, 1, newVal)
			saw = true
		} else {
			out = append(out, rawField...)
		}
	}
	if !saw {
		out = appendStringField(out, 1, newVal)
	}
	return out
}

func decodeStepPayload(stepIdx, stepType int, payload []byte) (model.Turn, bool) {
	var metaBytes, userBytes, plannerBytes []byte
	b := payload
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 5:
				metaBytes = v
			case 19:
				userBytes = v
			case 20:
				plannerBytes = v
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}

	ts, turnID := decodeStepMeta(metaBytes)

	switch stepType {
	case StepTypeUserInput:
		text := decodeUserInputText(userBytes)
		text = stripUserRequestWrapper(text)
		if strings.TrimSpace(text) == "" {
			return model.Turn{}, false
		}
		return model.Turn{
			ID:          turnID,
			Role:        model.RoleUser,
			Content:     text,
			Timestamp:   ts,
			SourceIndex: stepIdx,
		}, true

	case StepTypePlannerResponse:
		text, thinking, tools := decodePlannerResponse(plannerBytes)
		if strings.TrimSpace(text) == "" && len(tools) == 0 {
			return model.Turn{}, false
		}
		return model.Turn{
			ID:          turnID,
			Role:        model.RoleAssistant,
			Content:     text,
			Thinking:    thinking,
			ToolCalls:   tools,
			Timestamp:   ts,
			SourceIndex: stepIdx,
		}, true
	}
	return model.Turn{}, false
}

func decodeStepMeta(b []byte) (time.Time, string) {
	var ts time.Time
	var id string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 1:
				ts = decodeTimestamp(v)
			case 12:
				id = string(v)
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	return ts, id
}

func decodeUserInputText(b []byte) string {
	var f2 string
	var items []string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 2:
				f2 = string(v)
			case 3:
				if s := extractFirstStringField(v, 1); s != "" {
					items = append(items, s)
				}
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	if strings.TrimSpace(f2) != "" {
		return f2
	}
	return strings.Join(items, "\n")
}

func decodePlannerResponse(b []byte) (text string, thinking string, tools []model.ToolCall) {
	var f1, f8 string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 1:
				f1 = string(v)
			case 3:
				thinking = string(v)
			case 7:
				if tc, ok := decodeToolCall(v); ok {
					tools = append(tools, tc)
				}
			case 8:
				f8 = string(v)
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	if strings.TrimSpace(f8) != "" {
		text = f8
	} else {
		text = f1
	}
	return text, thinking, tools
}

func decodeToolCall(b []byte) (model.ToolCall, bool) {
	var id, name, argsJSON string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 1:
				id = string(v)
			case 2:
				name = string(v)
			case 3:
				argsJSON = string(v)
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	if name == "" {
		return model.ToolCall{}, false
	}
	var args map[string]any
	if argsJSON != "" {
		_ = json.Unmarshal([]byte(argsJSON), &args)
	}
	return model.NormalizeToolCall(id, name, args)
}

// decodeToolExecutionResult extracts the tool call ID (field 5.4.1) and output text
// (field 140.2.1) from a StepTypeToolExecution (132) step payload.
func decodeToolExecutionResult(payload []byte) (callID, output string) {
	var metaBytes, execBytes []byte
	b := payload
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			switch num {
			case 5:
				metaBytes = v
			case 140:
				execBytes = v
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}

	// field 5 -> field 4 (tool_call) -> field 1 (call_id)
	if tcBytes := extractFirstBytesField(metaBytes, 4); len(tcBytes) > 0 {
		callID = extractFirstStringField(tcBytes, 1)
	}
	// field 140 -> field 2 (tool_output) -> field 1 (text)
	if outBytes := extractFirstBytesField(execBytes, 2); len(outBytes) > 0 {
		output = cleanAgyToolOutput(extractFirstStringField(outBytes, 1))
	}
	return callID, output
}

func cleanAgyToolOutput(s string) string {
	s = strings.TrimSpace(s)
	// Strip Antigravity's leading Created At / Completed At timestamps from tool outputs.
	for {
		if strings.HasPrefix(s, "Created At: ") || strings.HasPrefix(s, "Completed At: ") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
		}
		break
	}
	return s
}

func extractFirstBytesField(b []byte, target protowire.Number) []byte {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			if num == target {
				return v
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	return nil
}

func extractFirstStringField(b []byte, target protowire.Number) string {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			if num == target {
				return string(v)
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	return ""
}

func stripUserRequestWrapper(s string) string {
	const startTag = "<USER_REQUEST>"
	const endTag = "</USER_REQUEST>"
	if i := strings.Index(s, startTag); i >= 0 {
		if j := strings.Index(s[i+len(startTag):], endTag); j >= 0 {
			return strings.TrimSpace(s[i+len(startTag) : i+len(startTag)+j])
		}
	}
	return strings.TrimSpace(s)
}

func decodeTrajectoryWorkspace(blob []byte) string {
	var ws string
	b := blob
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				break
			}
			b = b[m:]
			if num == 7 {
				ws = string(v)
			} else if num == 1 && ws == "" {
				ws = extractFirstStringField(v, 1)
			}
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
		}
	}
	return ws
}
