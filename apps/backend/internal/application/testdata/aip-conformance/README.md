# AIP conformance fixtures: trust score composition

The three `trust-score-*.json` files are copies of the trust score fixtures of
the AIP conformance suite, <https://github.com/opena2a-standards/aip-conformance>
(`fixtures/`, commit `f1e94accb0844ee720ea2c6726213f0dbc25e5c8`, Apache-2.0),
byte for byte. `trust_composition_fixtures_test.go` replays them against the
trust calculator's composition (AIP-SPEC §6.1, algorithm version 2).

Do not edit them here. To update, copy the files from the suite again and
change the commit above.
