package require

type TestingT interface {
	Errorf(format string, args ...interface{})
}

type Assertions struct{}

func Contains(t TestingT, s, contains interface{}, msgAndArgs ...interface{}) {}

func NotContains(t TestingT, s, contains interface{}, msgAndArgs ...interface{}) {}

func (a *Assertions) Contains(s, contains interface{}, msgAndArgs ...interface{}) {}

func (a *Assertions) NotContains(s, contains interface{}, msgAndArgs ...interface{}) {}
