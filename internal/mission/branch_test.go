package mission

import "testing"

func TestOriginBranch(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"main", "main"},
		{" jarush/ag-loop ", "jarush/ag-loop"},
		{"origin/main", "main"},
		{"origin/jarush/ag-loop", "jarush/ag-loop"},
		{"refs/heads/feat/x", "feat/x"},
		{"refs/remotes/origin/feat/x", "feat/x"},
		{"origin/", ""},
		{"", ""},
		{"originals/x", "originals/x"},
	}

	for _, tt := range tests {
		if got := OriginBranch(tt.in); got != tt.want {
			t.Errorf("OriginBranch(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestBaseBranchStripsOriginPrefix(t *testing.T) {
	ms := Mission{
		BaseBranches:     map[string]string{"app": "origin/main", "docs": "origin/"},
		CheckoutBranches: map[string]string{"app": "refs/heads/jane/fix"},
	}

	if got := ms.BaseBranch("app", "trunk"); got != "main" {
		t.Errorf("BaseBranch(app) = %q, want main", got)
	}

	if got := ms.BaseBranch("docs", "trunk"); got != "trunk" {
		t.Errorf("BaseBranch(docs) = %q, want the default", got)
	}

	if got := ms.CheckoutBranch("app"); got != "jane/fix" {
		t.Errorf("CheckoutBranch(app) = %q, want jane/fix", got)
	}
}
