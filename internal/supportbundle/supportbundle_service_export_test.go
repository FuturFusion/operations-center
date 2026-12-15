package supportbundle

import "time"

func (s *supportBundleService) SetTimeout(timeout time.Duration) {
	s.timeout = timeout
}
