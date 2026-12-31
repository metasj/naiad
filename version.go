package main

// ---- Version
//
// Light and the fuller versions have one number, because they read and write the same wiki file, folder of files and
// addresses. FORMAT.md says what they share. From 0.1 on, addresses that work go on working.

const version = "0.1"

// flavor is the name of this version. build.sh on the branch all sets it.
var flavor = "Light"

func about() string { return "Naiad " + flavor + " " + version }
