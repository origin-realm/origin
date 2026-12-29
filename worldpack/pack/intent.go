package pack

// IntentFunc resolves one step's authored action without advancing the world.
type IntentFunc func(step int, previous, input []byte) (StepIntent, error)

// IntentLaw offers the ordinary standalone check and a fresh, equivalent
// check for one command. It does not supply a writer, replay or resident seat.
type IntentLaw struct {
	Ordinary IntentFunc
	New      func() IntentFunc
}
