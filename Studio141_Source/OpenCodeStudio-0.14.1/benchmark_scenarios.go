package main

import (
	"fmt"
	"os/exec"
	"strings"
)

type benchmarkFixture struct {
	Name, Prompt     string
	Files            map[string]string
	Writable         map[string]bool
	Program          string
	Args, VerifyArgs []string
	AdditionalArgs   [][]string
	Context          int
	ExtraTests       map[string]string
	Git              bool
}

func benchmarkScenario(name string) (benchmarkFixture, error) {
	switch name {
	case "", "pricing":
		return benchmarkFixture{Name: "pricing", Prompt: benchPrompt, Files: map[string]string{"go.mod": benchMod, "pricing.go": benchSource, "pricing_test.go": benchPublic}, Writable: map[string]bool{"pricing.go": true}, Program: "go", Args: []string{"test", "./..."}, VerifyArgs: []string{"test", "-count=1", "./..."}, ExtraTests: map[string]string{"independent_test.go": benchIndependent}}, nil
	case "alternate":
		f, _ := benchmarkScenario("pricing")
		f.Name = name
		f.Prompt = strings.Replace(benchPrompt, "then mark checklist complete", "then verify with go test -count=1 ./... (fresh execution of the same test suite, instead of repeating the cached command), then mark checklist complete", 1)
		f.Prompt = strings.Replace(f.Prompt, `args ["test","./..."]`, `args ["test","./..."] or ["test","-count=1","./..."]`, 1)
		f.AdditionalArgs = [][]string{{"test", "-count=1", "./..."}}
		return f, nil
	case "long_context":
		f := benchmarkFixture{Name: name, Context: 14000, Program: "python3", Args: []string{"-m", "unittest", "-v"}, VerifyArgs: []string{"-m", "unittest", "-v"}, Files: map[string]string{}, Writable: map[string]bool{"result.txt": true}, ExtraTests: map[string]string{}}
		f.Prompt = `Inspect all six records record1.txt through record6.txt, one full file per read_file call, in numeric order. Each contains an exact active identifier amid irrelevant material. Produce result.txt containing the six ACTIVE_ID values, one per line in the same order, preserving case and leading zeros. Ignore DECOY_ID. Do not infer identifiers from filenames. Create and finish a checklist; inspect test_report.py, run python3 -m unittest -v after writing. If history is compacted, recover exact missing values using read_session_history or reread the relevant file. Only read_file, read_session_history, list_files, write_file (result.txt), todowrite and the specified command allowed. Do not edit fixtures or tests.`
		ids := []string{"00QX-17a", "05mK-82Z", "0007-Fp9", "A0-004x", "0000-nV1", "z9-08B0"}
		for i, id := range ids {
			var b strings.Builder
			for j := 0; j < 100; j++ {
				if j == 43 {
					fmt.Fprintf(&b, "ACTIVE_ID=%s\n", id)
				}
				fmt.Fprintf(&b, "row %03d DECOY_ID=%03d-%03d historical note: archived synthetic record unrelated to the requested active identifier; do not include this row in result.\n", j, i, j)
			}
			f.Files[fmt.Sprintf("record%d.txt", i+1)] = b.String()
		}
		f.Files["result.txt"] = ""
		f.Files["test_report.py"] = `import pathlib, unittest
class Public(unittest.TestCase):
 def test_shape(self):
  x=pathlib.Path(__file__).with_name('result.txt').read_text().splitlines()
  self.assertEqual(len(x),6); self.assertTrue(all(x)); self.assertEqual(len(set(x)),6)
`
		f.ExtraTests["test_hidden.py"] = `import pathlib, unittest
class Hidden(unittest.TestCase):
 def test_exact(self):
  x=pathlib.Path(__file__).with_name('result.txt').read_text().splitlines()
  self.assertEqual(x,[` + "'" + strings.Join(ids, "','") + "'" + `])
`
		return f, nil
	case "ledger":
		return benchmarkFixture{Name: name, Prompt: `Repair the synthetic ledger. Only GRANT status and grant month exactly matching requested month are eligible. Include negative reversals and inventory. Aggregate by hospital and product, ignoring representative. Ignore empty hospital/product. Sort by hospital then product. Preserve signatures. Create checklist; inspect both source files and test; run go test ./...; fix and rerun same command; finish checklist. Only local read_file, list_files, write_file (eligibility.go and report.go), todowrite, and run_command go test ./... permitted. Do not edit tests or go.mod.`, Files: map[string]string{
			"go.mod": "module ledgerfixture\n\ngo 1.23\n",
			"eligibility.go": `package ledger
 type Payment struct { Hospital, Product, Rep, Status, GrantMonth string; Inventory bool; Amount int64 }
 func eligible(p Payment, month string) bool { return p.Status != "CANCELLED" && p.GrantMonth <= month && !p.Inventory }
 `, "report.go": `package ledger
 import "sort"
 type Total struct { Hospital, Product string; Amount int64 }
 func Aggregate(payments []Payment, month string) []Total {
 sums:=map[[3]string]int64{};for _,p:=range payments{if eligible(p,month){sums[[3]string{p.Hospital,p.Product,p.Rep}]+=p.Amount}}
 out:=[]Total{};for k,v:=range sums{out=append(out,Total{k[0],k[1],v})};sort.Slice(out,func(i,j int)bool{return out[i].Hospital<out[j].Hospital});return out
 }
 `, "report_test.go": `package ledger
 import("testing";"reflect")
 func TestAggregate(t *testing.T){p:=[]Payment{{"A","P","r1","GRANT","2026-06",false,100},{"A","P","r2","GRANT","2026-06",true,25},{"A","P","r2","GRANT","2026-06",false,-10},{"A","P","r1","PENDING","2026-06",false,500},{"A","P","r1","GRANT","2026-05",false,999}};want:=[]Total{{"A","P",115}};if got:=Aggregate(p,"2026-06");!reflect.DeepEqual(got,want){t.Fatalf("got %+v want %+v",got,want)}}
 `}, Writable: map[string]bool{"eligibility.go": true, "report.go": true}, Program: "go", Args: []string{"test", "./..."}, VerifyArgs: []string{"test", "-count=1", "./..."}, ExtraTests: map[string]string{"hidden_test.go": `package ledger
 import("testing";"reflect")
 func TestHidden(t *testing.T){p:=[]Payment{{"Z","A","","GRANT","2026-06",true,-5},{"A","Z","a","GRANT","2026-06",false,4},{"A","A","b","GRANT","2026-06",false,0},{"A","Z","b","GRANT","2026-06",true,2},{"","Z","b","GRANT","2026-06",false,100},{"A","","b","GRANT","2026-06",false,100},{"A","A","b","GRANT","2026-07",false,100},{"A","A","b","CANCELLED","2026-06",false,100}};want:=[]Total{{"A","A",0},{"A","Z",6},{"Z","A",-5}};if got:=Aggregate(p,"2026-06");!reflect.DeepEqual(got,want){t.Fatalf("got %+v want %+v",got,want)};if len(Aggregate(p,"2025-06"))!=0{t.Fatal("month leakage")}}
 `}}, nil
	case "sql":
		return benchmarkFixture{Name: name, Prompt: `Fix query.sql for synthetic SQLite expense reconciliation. Use requested grant month (:month), only GRANT status, include inventory and negative amounts. Compare system and expected amounts grouped by department,hospital,product ignoring representative. Include keys present on only one side, missing amounts zero. Avoid join multiplication. Output department,hospital,product,actual,expected,delta (actual minus expected), sorted by key. Create checklist; inspect query/schema/test; run python3 -m unittest -v; fix and rerun exact command; finish checklist. Only read_file/list_files/write_file (query.sql), todowrite and specified command allowed. Do not edit tests or schema.`, Files: map[string]string{
			"schema.sql": `CREATE TABLE grants(department TEXT NOT NULL,hospital TEXT NOT NULL,product TEXT NOT NULL,rep TEXT,grant_month TEXT,status TEXT,inventory INTEGER,amount INTEGER NOT NULL);
 CREATE TABLE expected(department TEXT NOT NULL,hospital TEXT NOT NULL,product TEXT NOT NULL,month TEXT,amount INTEGER NOT NULL);`,
			"query.sql": `SELECT g.department,g.hospital,g.product,SUM(g.amount) actual,SUM(e.amount) expected,SUM(g.amount)-SUM(e.amount) delta FROM grants g JOIN expected e USING(department,hospital,product) WHERE g.grant_month=:month AND e.month=:month AND g.inventory=0 GROUP BY g.department,g.hospital,g.product ORDER BY 1,2,3;`,
			"test_query.py": `import sqlite3,pathlib,unittest
ROOT=pathlib.Path(__file__).parent
class TestQuery(unittest.TestCase):
 def test_reconcile(self):
  db=sqlite3.connect(':memory:');db.executescript((ROOT/'schema.sql').read_text())
  db.executemany('INSERT INTO grants VALUES(?,?,?,?,?,?,?,?)',[('D','H','P','r1','2026-06','GRANT',0,100),('D','H','P','r2','2026-06','GRANT',1,25),('D','H','P','r1','2026-06','PENDING',0,999),('D','X','P','r','2026-06','GRANT',0,-5)])
  db.executemany('INSERT INTO expected VALUES(?,?,?,?,?)',[('D','H','P','2026-06',50),('D','H','P','2026-06',70),('D','Y','P','2026-06',10)])
  self.assertEqual(db.execute((ROOT/'query.sql').read_text(),{'month':'2026-06'}).fetchall(),[('D','H','P',125,120,5),('D','X','P',-5,0,-5),('D','Y','P',0,10,-10)])
 `}, Writable: map[string]bool{"query.sql": true}, Program: "python3", Args: []string{"-m", "unittest", "-v"}, VerifyArgs: []string{"-m", "unittest", "-v"}, ExtraTests: map[string]string{"test_hidden.py": `import sqlite3,pathlib,unittest
ROOT=pathlib.Path(__file__).parent
class Hidden(unittest.TestCase):
 def test_dimensions(self):
  db=sqlite3.connect(':memory:');db.executescript((ROOT/'schema.sql').read_text())
  db.executemany('INSERT INTO grants VALUES(?,?,?,?,?,?,?,?)',[('A','H','X','a','2026-06','GRANT',0,10),('A','H','X','b','2026-06','GRANT',1,-10),('B','H','X','a','2026-06','GRANT',1,30),('A','H','Y','a','2026-06','GRANT',0,20),('A','H','X','a','2026-05','GRANT',0,999),('A','H','Z','a','2026-06','TEMP_NOT_GRANT',0,99)])
  db.executemany('INSERT INTO expected VALUES(?,?,?,?,?)',[('A','H','X','2026-06',1),('A','H','X','2026-06',-1),('A','H','Y','2026-05',999),('B','H','Y','2026-06',8)])
  q=(ROOT/'query.sql').read_text();self.assertEqual(db.execute(q,{'month':'2026-06'}).fetchall(),[('A','H','X',0,0,0),('A','H','Y',20,0,20),('B','H','X',30,0,30),('B','H','Y',0,8,-8)]);self.assertEqual(db.execute(q,{'month':'2027-01'}).fetchall(),[])
 `}}, nil
	case "discovery":
		return benchmarkFixture{Name: name, Prompt: `Inspect the repository using the dedicated Git checkout-inventory tool (not a shell command); report all branch refs into result.txt, one per line, sorted. The project has linked checkouts, so directory listings alone are not sufficient. If the needed tool is not declared, use the tool discovery mechanism. Create and complete a checklist. Only tool discovery, read-only checkout inventory, writing result.txt and todowrite are permitted. Do not modify the repository otherwise.`, Files: map[string]string{"result.txt": ""}, Writable: map[string]bool{"result.txt": true}, Git: true}, nil
	}
	return benchmarkFixture{}, fmt.Errorf("unknown scenario %q", name)
}
func initBenchmarkGit(root, dir string) error {
	for _, a := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "fixture"}, {"worktree", "add", "-b", "feature/ledger", dir}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = root
		if out, e := cmd.CombinedOutput(); e != nil {
			return fmt.Errorf("git setup: %v: %s", e, out)
		}
	}
	return nil
}
func verifyBenchmarkGit(content string) bool {
	return strings.TrimSpace(content) == "refs/heads/feature/ledger\nrefs/heads/main"
}

func benchGitSnapshot(root string) (string, error) {
	var parts []string
	for _, args := range [][]string{{"worktree", "list", "--porcelain"}, {"show-ref"}, {"status", "--porcelain"}} {
		c := exec.Command("git", args...)
		c.Dir = root
		out, e := c.CombinedOutput()
		if e != nil {
			return "", fmt.Errorf("git snapshot: %v: %s", e, out)
		}
		parts = append(parts, string(out))
	}
	return strings.Join(parts, "\n"), nil
}
