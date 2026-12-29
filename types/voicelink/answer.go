package voicelink

// Question is a request of an agent that waits for the person, together with
// what the person said to it.
type Question struct {
	Text string `json:"text"`
	// Choices are the answers to a permission request, as the screen shows
	// them. Items are the questions of an agent, in order.
	Choices []Choice `json:"choices,omitempty"`
	Items   []Item   `json:"items,omitempty"`
	// Work is what the agent does now, to find out if the words stop it. Text
	// is then the request that waits meanwhile, or empty.
	Work string `json:"work,omitempty"`
	// Before is what the person said earlier, Heard what the voice said last,
	// and Said the person's words.
	Before string `json:"before,omitempty"`
	Heard  string `json:"heard,omitempty"`
	Said   string `json:"said"`
	// Details is what the agent said and does, for a question about the request.
	Details string `json:"details,omitempty"`
	// Open means that the person still speaks. More words follow Said.
	Open bool `json:"open,omitempty"`
	// Missed asks if the words need the agent, although the voice answered them
	// alone.
	Missed bool `json:"missed,omitempty"`
	// Handed asks if the words need the agent, although the voice handed them
	// over.
	Handed bool `json:"handed,omitempty"`
	// Leaving asks if the words end the call.
	Leaving bool `json:"leaving,omitempty"`
}

// Choice is one answer to a permission request.
type Choice struct {
	ID    string `json:"id"`
	Means string `json:"means"`
}

// Item is one question with the options that the agent offers.
type Item struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Multiple bool     `json:"multiple,omitempty"`
}

// Answer is what the person's words mean: the ID of a choice, or one text for
// each question. It is empty when the words do not answer the request.
type Answer struct {
	Choice string   `json:"choice,omitempty"`
	Items  []string `json:"items,omitempty"`
	// Reply answers a question of the person about the request.
	Reply string `json:"reply,omitempty"`
	// Stop means that the work must end or wait now.
	Stop bool `json:"stop,omitempty"`
	// Agent means that the words need the agent. Reply then tells the person
	// that the agent looks into it.
	Agent bool `json:"agent,omitempty"`
	// Leave means that the call must end now. With Agent the words also hold
	// work.
	Leave bool `json:"leave,omitempty"`
}
