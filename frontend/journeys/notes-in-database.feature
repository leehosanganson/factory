@issue-981
Feature: Ask an agent to change words in notes that Factory keeps in its database
  Everybody writes in the same note. An agent suggests changes, and a person decides about them.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"
    And the note "Seeds to buy" that says "Tomatoes and basil."

  @phone
  Scenario: Keep a change that an agent suggests
    When I tell the agent "Add chives" about the whole note
    Then the agent suggests a change
    When I press "Keep all"
    Then the note says "Tomatoes, basil and chives."

  @phone
  Scenario: Turn down a change that an agent suggests
    When I tell the agent "Add chives" about the whole note
    Then the agent suggests a change
    When I press "Drop all"
    Then the note says "Tomatoes and basil."

  @phone
  Scenario: Keep writing while the agent works
    When I tell the agent "Add chives" about the whole note
    And I add the line "And a watering can."
    Then the agent suggests a change
    When I press "Keep all"
    Then the note says "Tomatoes, basil and chives."
    And the note says "And a watering can."

  Scenario: The agent and I changed the same line
    When I leave the note
    And I ask for "Add chives to the seeds"
    Then the agent answers "I added chives."
    When I change the note "Seeds to buy" to "Tomatoes, basil and mint."
    And I open the Board
    And I open the ticket "Add chives to the seeds"
    And I choose the agent’s version of "Seeds to buy"
    And I press "Confirm"
    Then the ticket is done
    And the note "Seeds to buy" in "Garden" says "Tomatoes, basil and chives."

  Scenario: Decide again when a note changes before I confirm
    When I leave the note
    And I ask for "Write three planting notes"
    Then the agent answers "I wrote three planting notes."
    When I create the note "beans" in another tab
    And I press "Confirm"
    Then I choose again for "beans"
    When I keep my version of "beans"
    And I press "Confirm"
    Then the ticket is done
    And the note "Peas" in "Garden" says "Sow in March."
