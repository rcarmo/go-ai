package durable

type ownershipNode struct {
	task bool
	id   ID
}

// Iterative memoization validates many starting points in a single immutable
// candidate. Each edge is traversed once even in a 20,000-deep chain.
type ownershipValidation struct {
	state map[ownershipNode]bool // false is visiting, true is validated
	path  []ownershipNode
}

func (v *ownershipValidation) walk(node ownershipNode, next func(ownershipNode) (ownershipNode, error), cycle string) error {
	if v.state == nil {
		v.state = make(map[ownershipNode]bool)
	}
	path := v.path[:0]
	for node.id != 0 {
		if done, seen := v.state[node]; seen {
			if !done {
				return reject(cycle)
			}
			break
		}
		v.state[node] = false
		path = append(path, node)
		var err error
		node, err = next(node)
		if err != nil {
			return err
		}
	}
	for _, member := range path {
		v.state[member] = true
	}
	v.path = path[:0]
	return nil
}

func (v *ownershipValidation) combined(s Snapshot, id ID) error {
	return v.walk(ownershipNode{task: true, id: id}, func(node ownershipNode) (ownershipNode, error) {
		if node.task {
			task, ok := s.Tasks[node.id]
			if !ok {
				return ownershipNode{}, reject("ownership task missing")
			}
			if task.Owner != 0 {
				return ownershipNode{task: true, id: task.Owner}, nil
			}
			return ownershipNode{id: task.Conversation}, nil
		}
		conversation, ok := s.Conversations[node.id]
		if !ok {
			return ownershipNode{}, reject("ownership conversation missing")
		}
		return ownershipNode{task: true, id: conversation.Owner}, nil
	}, "combined task/conversation ownership cycle")
}
