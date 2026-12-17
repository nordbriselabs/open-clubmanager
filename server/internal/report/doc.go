package report

import "github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"

// newDoc starts the PDF of a report. Every report starts its PDF here, so all
// of them print the club name at the top of each page when one is set
// (the local setting "club name for printouts"). An empty name prints no
// header and leaves the report as it was.
func newDoc(landscape bool, club string) *pdfdoc.Doc {
	d := pdfdoc.New(landscape)
	d.SetHeader(club)
	return d
}
