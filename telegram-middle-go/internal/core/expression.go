// 安全的小型条件表达式求值器：供 decision_table.yaml 的 when / action.if 使用。
// 支持语法：
//
//	path == value / path != value / path in (v1, v2, ...)
//	and / or / not / 括号 / true / false / 字符串 / 数字
//
// 不支持函数调用、算术、赋值，杜绝注入。
// 对应 TS src/core/expression.ts。
package core

import (
	"fmt"
	"strings"
)

// Env 表达式求值环境（嵌套 map[string]any）。
type Env map[string]any

// Condition 编译后的条件函数。
type Condition func(env Env) bool

type exprTokenType int

const (
	tokIdent exprTokenType = iota
	tokString
	tokNumber
	tokOp
	tokLParen
	tokRParen
	tokComma
	tokKw
)

type exprToken struct {
	typ   exprTokenType
	value string
}

var exprKeywords = map[string]bool{"and": true, "or": true, "not": true, "in": true, "true": true, "false": true}

func isExprDigit(b byte) bool { return b >= '0' && b <= '9' }
func isExprIdentStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_'
}
func isExprIdentPart(b byte) bool { return isExprIdentStart(b) || isExprDigit(b) || b == '.' }

func tokenizeExpr(src string) ([]exprToken, error) {
	tokens := []exprToken{}
	rs := []rune(src)
	i := 0
	for i < len(rs) {
		ch := rs[i]
		if isJSWhitespaceRune(ch) {
			i++
			continue
		}
		switch ch {
		case '(':
			tokens = append(tokens, exprToken{tokLParen, "("})
			i++
			continue
		case ')':
			tokens = append(tokens, exprToken{tokRParen, ")"})
			i++
			continue
		case ',':
			tokens = append(tokens, exprToken{tokComma, ","})
			i++
			continue
		case '=':
			if i+1 < len(rs) && rs[i+1] == '=' {
				tokens = append(tokens, exprToken{tokOp, "=="})
				i += 2
				continue
			}
		case '!':
			if i+1 < len(rs) && rs[i+1] == '=' {
				tokens = append(tokens, exprToken{tokOp, "!="})
				i += 2
				continue
			}
		case '\'', '"':
			quote := ch
			j := i + 1
			var b strings.Builder
			for j < len(rs) && rs[j] != quote {
				b.WriteRune(rs[j])
				j++
			}
			if j >= len(rs) {
				return nil, fmt.Errorf("表达式字符串未闭合: %s", src)
			}
			tokens = append(tokens, exprToken{tokString, b.String()})
			i = j + 1
			continue
		}
		if isExprDigit(byte(ch)) && ch < 128 {
			j := i
			for j < len(rs) && rs[j] < 128 && (isExprDigit(byte(rs[j])) || rs[j] == '.') {
				j++
			}
			tokens = append(tokens, exprToken{tokNumber, string(rs[i:j])})
			i = j
			continue
		}
		if ch < 128 && isExprIdentStart(byte(ch)) {
			j := i
			for j < len(rs) && rs[j] < 128 && isExprIdentPart(byte(rs[j])) {
				j++
			}
			word := string(rs[i:j])
			if exprKeywords[word] {
				tokens = append(tokens, exprToken{tokKw, word})
			} else {
				tokens = append(tokens, exprToken{tokIdent, word})
			}
			i = j
			continue
		}
		return nil, fmt.Errorf("表达式含非法字符 '%c': %s", ch, src)
	}
	return tokens, nil
}

// resolvePath 按点路径在 env 中取值；中间值不是对象时返回 nil（对应 JS undefined）。
func resolvePath(env Env, path string) any {
	var cur any = map[string]any(env)
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			if e, ok2 := cur.(Env); ok2 {
				m = map[string]any(e)
			} else {
				return nil
			}
		}
		cur = m[part]
	}
	return cur
}

type valueFn func(env Env) any

type exprParser struct {
	toks []exprToken
	pos  int
}

func (p *exprParser) peek() *exprToken {
	if p.pos < len(p.toks) {
		return &p.toks[p.pos]
	}
	return nil
}

func (p *exprParser) next() (exprToken, error) {
	if p.pos >= len(p.toks) {
		return exprToken{}, fmt.Errorf("表达式意外结束")
	}
	t := p.toks[p.pos]
	p.pos++
	return t, nil
}

func (p *exprParser) acceptKw(kw string) bool {
	t := p.peek()
	if t != nil && t.typ == tokKw && t.value == kw {
		p.pos++
		return true
	}
	return false
}

func (p *exprParser) parse() (Condition, error) {
	fn, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.toks) {
		return nil, fmt.Errorf("表达式多余内容 '%s'", p.toks[p.pos].value)
	}
	return func(env Env) bool { return jsTruthy(fn(env)) }, nil
}

func (p *exprParser) parseOr() (valueFn, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("or") {
		l := left
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = func(env Env) any { return jsTruthy(l(env)) || jsTruthy(r(env)) }
	}
	return left, nil
}

func (p *exprParser) parseAnd() (valueFn, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("and") {
		l := left
		r, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = func(env Env) any { return jsTruthy(l(env)) && jsTruthy(r(env)) }
	}
	return left, nil
}

func (p *exprParser) parseNot() (valueFn, error) {
	if p.acceptKw("not") {
		inner, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return func(env Env) any { return !jsTruthy(inner(env)) }, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (valueFn, error) {
	t := p.peek()
	if t == nil {
		return nil, fmt.Errorf("表达式意外结束")
	}
	if t.typ == tokLParen {
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		closeTok, err := p.next()
		if err != nil {
			return nil, err
		}
		if closeTok.typ != tokRParen {
			return nil, fmt.Errorf("缺少右括号")
		}
		return inner, nil
	}
	left, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	op := p.peek()
	if op != nil && op.typ == tokOp {
		p.next()
		right, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		opValue := op.value
		return func(env Env) any {
			a := left(env)
			b := right(env)
			if opValue == "==" {
				return jsStrictEqual(a, b)
			}
			return !jsStrictEqual(a, b)
		}, nil
	}
	if op != nil && op.typ == tokKw && op.value == "in" {
		p.next()
		open, err := p.next()
		if err != nil {
			return nil, err
		}
		if open.typ != tokLParen {
			return nil, fmt.Errorf("in 后缺少左括号")
		}
		list := []valueFn{}
		if first := p.peek(); first != nil && first.typ != tokRParen {
			v, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			list = append(list, v)
			for {
				nx := p.peek()
				if nx == nil || nx.typ != tokComma {
					break
				}
				p.next()
				v, err := p.parseValue()
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
		}
		closeTok, err := p.next()
		if err != nil {
			return nil, err
		}
		if closeTok.typ != tokRParen {
			return nil, fmt.Errorf("in 列表缺少右括号")
		}
		return func(env Env) any {
			a := left(env)
			for _, v := range list {
				if jsStrictEqual(v(env), a) {
					return true
				}
			}
			return false
		}, nil
	}
	return left, nil
}

func (p *exprParser) parseValue() (valueFn, error) {
	t, err := p.next()
	if err != nil {
		return nil, err
	}
	switch t.typ {
	case tokString:
		s := t.value
		return func(Env) any { return s }, nil
	case tokNumber:
		n := jsNumber(t.value)
		return func(Env) any { return n }, nil
	case tokKw:
		if t.value == "true" {
			return func(Env) any { return true }, nil
		}
		if t.value == "false" {
			return func(Env) any { return false }, nil
		}
	case tokIdent:
		path := t.value
		return func(env Env) any { return resolvePath(env, path) }, nil
	}
	return nil, fmt.Errorf("表达式出现意外 token '%s'", t.value)
}

// CompileCondition 编译条件表达式（语法错误返回 error）。
func CompileCondition(src string) (Condition, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("条件表达式不能为空")
	}
	toks, err := tokenizeExpr(src)
	if err != nil {
		return nil, err
	}
	p := &exprParser{toks: toks}
	return p.parse()
}

// MustCompileCondition 编译条件表达式，语法错误时 panic（测试/内部常量用）。
func MustCompileCondition(src string) Condition {
	c, err := CompileCondition(src)
	if err != nil {
		panic(err)
	}
	return c
}
