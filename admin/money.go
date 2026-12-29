package admin

import "context"

// addMoney adds the payments sections when the site sells something.
func (a *Admin) addMoney() {}

// moneyNumbers returns the dashboard's revenue numbers.
func (a *Admin) moneyNumbers(ctx context.Context, days int) ([]Stat, []ChartData, error) {
	return nil, nil, nil
}
