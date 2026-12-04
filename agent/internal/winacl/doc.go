// Package winacl sets and checks the access control lists of the agent's
// directories on Windows: the state directory with the node key, the log
// directory and the directory of the configuration. Every list it writes is
// protected, so nothing is inherited from ProgramData, whose default list
// lets every user create files.
//
// On other systems the package is empty; file modes do the job there.
package winacl
