package main
import ("testing"; "encoding/json")
func TestValidateAnswers(t *testing.T) {
 for _, tc := range []struct{ answer string; valid bool }{{"0",true},{"[0,1]",true},{"null",false},{"[null]",false},{"[1,null]",false},{"[0,0]",false},{"2",false},{"[]",false}} {
  q:=Quiz{Title:"Test",Questions:[]Question{{Q:"Pregunta",Options:[]string{"A","B"},Answer:json.RawMessage(tc.answer)}}}
  if (validate(&q)=="") != tc.valid {t.Errorf("answer %s: %s",tc.answer,validate(&q))}
 }
}
