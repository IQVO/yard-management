@bdd
Feature: A trailer at a door that closes or a slot that retires is relocated, or flagged
  ADR 0022, policy DisplacedTrailerRelocation: when the place a trailer stands at can no longer hold it (a dock-scheduling
  closure of the door takes effect, or facility-layout decommissions the spot or door) the yard requests a hostler move
  to the first free compatible spot; when no move can be requested it raises TrailerDisplacementUnresolved, once.

  Background:
    Given a yard site "WH1" with spots "WH1-Y01,WH1-Y02" and doors "WH1-D01:Both,WH1-D02:Both"

  Scenario: A docked trailer under a closure that takes effect is moved off the door
    Given trailer "TR-1" is docked at door "WH1-D02"
    When the door "WH1-D02" is closed for the next 2 hours
    Then the latest move of trailer "TR-1" is REQUESTED
    And the latest move of trailer "TR-1" has reason FROM_DOOR and performer HOSTLER
    And no "TrailerDisplacementUnresolved" event was published

  Scenario: A closure that starts later is taken by the sweep at its start, once
    Given trailer "TR-1" is docked at door "WH1-D02"
    And the door "WH1-D02" is closed from 30 minutes from now for 2 hours
    When the door closure sweep runs
    Then the response field "count" is 0
    And trailer "TR-1" has no open move
    When the clock advances 30 minutes
    And the door closure sweep runs
    Then the response field "count" is 1
    And the latest move of trailer "TR-1" has reason FROM_DOOR and performer HOSTLER
    When the door closure sweep runs
    Then the response field "count" is 0

  Scenario: A docked trailer under a closure with no free spot is flagged, not moved
    Given trailer "TR-1" is docked at door "WH1-D02"
    And trailer "TR-2" is parked
    And trailer "TR-3" is parked
    When the door "WH1-D02" is closed for the next 2 hours
    Then trailer "TR-1" has no open move
    And the event "TrailerDisplacementUnresolved" was published 1 time
    When the door closure sweep runs
    Then the response field "count" is 0
    And the event "TrailerDisplacementUnresolved" was published 1 time

  Scenario: A trailer whose door work is in progress is flagged, not moved
    Given trailer "TR-1" is docked at door "WH1-D02"
    And the dock operator starts door work on trailer "TR-1"
    When the door "WH1-D02" is closed for the next 2 hours
    Then trailer "TR-1" has no open move
    And trailer "TR-1" is DOCKED at DOOR "WH1-D02"
    And the event "TrailerDisplacementUnresolved" was published 1 time

  Scenario: A parked trailer on a retired spot is relocated
    Given trailer "TR-1" is parked
    When facility-layout delivers event "evt-gone-1" decommissioning slot "WH1-Y01"
    Then the latest move of trailer "TR-1" goes to SPOT "WH1-Y02"
    And the latest move of trailer "TR-1" has reason RELOCATE and performer HOSTLER

  Scenario: A trailer still secured at a door that closes is flagged, not moved
    Given trailer "TR-1" is docked at door "WH1-D02"
    And the dock operator secures trailer "TR-1" with RESTRAINT
    When the door "WH1-D02" is closed for the next 2 hours
    Then trailer "TR-1" has no open move
    And trailer "TR-1" is DOCKED at DOOR "WH1-D02"
    And the event "TrailerDisplacementUnresolved" was published 1 time

  Scenario: A closure scheduled twice requests one relocation
    Given trailer "TR-1" is docked at door "WH1-D02"
    When the door "WH1-D02" is closed for the next 2 hours
    And the door "WH1-D02" is closed for the next 2 hours
    And the door closure sweep runs
    Then the response field "count" is 0
    And the latest move of trailer "TR-1" has reason FROM_DOOR and performer HOSTLER
    And the event "YardMoveRequested" was published 3 times

  Scenario: A closure lifted before its start is not swept
    Given trailer "TR-1" is docked at door "WH1-D02"
    And the door "WH1-D02" is closed from 30 minutes from now for 2 hours
    When the closure of door "WH1-D02" is lifted
    And the clock advances 30 minutes
    And the door closure sweep runs
    Then the response field "count" is 0
    And trailer "TR-1" has no open move
    And no "TrailerDisplacementUnresolved" event was published
