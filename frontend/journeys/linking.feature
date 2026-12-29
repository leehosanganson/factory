Feature: Links to the work in a project
  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"
    And the ticket "Order the soil"
    And I open the project "Garden"
    And the note "Raised beds" that says "Use cedar."

  Scenario: Link a ticket in a note
    When I add the line "See @soil"
    And I pick the asset "Order the soil"
    Then the note links to the ticket "Order the soil"

  Scenario: Return from a ticket to the note that mentions it
    When I add the line "See @soil"
    And I pick the asset "Order the soil"
    Then the note links to the ticket "Order the soil"
    And the ticket lists the note "Raised beds"
    When I reload the ticket
    Then I can follow Linked from back to "Raised beds"

  Scenario: Follow a note in an agent's reply
    When I ask for "Find the plans for the beds"
    Then the reply opens the note "Raised beds"

  Scenario: Link a decision in a comment by its ID
    When I mark the note as a decision
    And I write down the ID of the note
    And I open the ticket "Order the soil"
    And I start a comment with that ID
    And I pick the asset "Raised beds"
    And I post the comment
    Then the comment links to the decision "Raised beds"
