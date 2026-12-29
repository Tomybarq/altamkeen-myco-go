package views

// Option is one <select> choice.
type Option struct {
	Value, Label string
	Selected     bool
}

// BondRow is one bond as shown in lists and on its own page.
type BondRow struct {
	Number, Amount, Status, StatusKey, Channel, Issued, Paid, Cause, Donor, Href string
}

// BondListPage is the view model of /associations/{id}/bonds.
type BondListPage struct {
	AssociationID uint64
	Rows          []BondRow
	NextHref      string
	FirstHref     string
	Search        string
	Error         string
	NewHref       string
	DashHref      string
	GeneratedIn   string
}

// BondShowPage is the view model of one bond.
type BondShowPage struct {
	AssociationID uint64
	Bond          BondRow
	BackHref      string
	PayAction     string
	CanPay        bool
	Methods       []Option
	Flash, Error  string
}

// BondFormPage is the view model of the issue-bond form.
type BondFormPage struct {
	AssociationID                        uint64
	Action, BackHref                     string
	DonorID, CauseID, MarketerID, Amount string
	Channels, Currencies                 []Option
	Error                                string
}
