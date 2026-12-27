// Package cleanroom runs clean rooms: Crude itself, with a copy of one
// workspace folder, inside a throwaway microVM, and driven from the host over
// the Agent Client Protocol (ACP).
//
// The host side is the trampoline. It is the only authority over the
// virtual machine and over everything that crosses its wall:
//
//   - It starts, stops and removes the virtual machine with the pinned
//     microsandbox runtime. The project enters through one read-only mount
//     and is copied inside; nothing in the guest can write a host file.
//   - It relays the ACP conversation between the host's agent harness and the
//     Crude agent in the guest, writes one audit record for every message in
//     both directions, and refuses every guest request for the host's files,
//     terminals or any method outside the ACP conversation.
//   - It answers the guest's model requests through the model relay. The
//     guest holds no credential: the relay adds the saved account's
//     credentials on the host, only for the accounts that the clean room
//     names, and audits each request.
//   - It brings changes back only on request: the guest lists its changes,
//     the host checks every path and the bytes it copied in, and the person
//     reviews them before Crude writes them through the workspace.
//
// Package guest is the other side: the launcher that runs inside the virtual
// machine. Both sides use the paths and formats in this package.
package cleanroom
