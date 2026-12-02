package store

import "sideband/internal/security"

// ListIPRules returns all persisted IP/CIDR firewall & admin access rules.
func (s *Store) ListIPRules() ([]security.IPRule, error) {
	rows, err := s.db.Query(`SELECT id, cidr, action, description FROM ip_rules ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []security.IPRule
	for rows.Next() {
		var r security.IPRule
		if err := rows.Scan(&r.ID, &r.CIDR, &r.Action, &r.Description); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateIPRule adds an IP/CIDR rule (allow, block, or admin_allow).
func (s *Store) CreateIPRule(r security.IPRule) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO ip_rules (cidr, action, description) VALUES (?, ?, ?)`,
		r.CIDR, r.Action, r.Description)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteIPRule removes an IP/CIDR rule by ID.
func (s *Store) DeleteIPRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM ip_rules WHERE id = ?`, id)
	return err
}
