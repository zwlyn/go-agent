package main

func (c *Core) pendingPermissions() map[string]*Permission {
	out := map[string]*Permission{}
	for _, p := range c.permissions.List("") {
		v := p
		out[p.ID] = &v
	}
	return out
}
func resolveTestPermission(c *Core, p *Permission, allow bool) {
	d := "reject"
	if allow {
		d = "once"
	}
	if e := c.permissions.Resolve(p.SessionID, p.ID, d, nil); e != nil {
		panic(e)
	}
}
