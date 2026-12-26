package main

import (
	"bytes"
	"encoding/json"
	"errors"
)

// jsonObject keeps member order so an edited settings file stays recognisable.
type jsonObject []jsonMember

type jsonMember struct {
	key   string
	value json.RawMessage
}

func parseObject(src []byte) (jsonObject, error) {
	if len(bytes.TrimSpace(src)) == 0 {
		return jsonObject{}, nil
	}
	if !json.Valid(src) {
		return nil, errors.New("JSON 格式无效")
	}
	dec := json.NewDecoder(bytes.NewReader(src))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("顶层不是 JSON 对象")
	}
	var obj jsonObject
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, errors.New("JSON 键无效")
		}
		if seen[key] {
			return nil, errors.New("JSON 含重复的键 " + key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		obj = append(obj, jsonMember{key, value})
	}
	return obj, nil
}

func (o jsonObject) get(key string) (json.RawMessage, bool) {
	for _, m := range o {
		if m.key == key {
			return m.value, true
		}
	}
	return nil, false
}

func (o jsonObject) set(key string, value json.RawMessage) jsonObject {
	for i, m := range o {
		if m.key == key {
			o[i].value = value
			return o
		}
	}
	return append(o, jsonMember{key, value})
}

func (o jsonObject) remove(key string) jsonObject {
	for i, m := range o {
		if m.key == key {
			return append(o[:i:i], o[i+1:]...)
		}
	}
	return o
}

func (o jsonObject) compact() json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.key)
		b.Write(k)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func (o jsonObject) indented() ([]byte, error) {
	var b bytes.Buffer
	if err := json.Indent(&b, o.compact(), "", "  "); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	if json.Compact(&x, a) != nil || json.Compact(&y, b) != nil {
		return false
	}
	return bytes.Equal(x.Bytes(), y.Bytes())
}

func jsonString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}
