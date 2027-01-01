@issue-981 @phone
Feature: Ask an agent to change words in notes that Factory keeps in its database
  Everybody writes in the same note. An agent suggests changes, and a person decides about them.

  Background:
    Given a Factory that is ready for work
    And the notes "Garden" in the database
    And I am signed in
    And I can open the project "Garden"
    And the note "Seeds to buy" that says "Tomatoes and basil."

  Scenario: Keep a change that an agent suggests
    When I tell the agent "Add chives" about the whole note
    Then the agent suggests a change
    When I press "Keep all"
    Then the note says "Tomatoes, basil and chives."

  Scenario: Turn down a change that an agent suggests
    When I tell the agent "Add chives" about the whole note
    Then the agent suggests a change
    When I press "Drop all"
    Then the note says "Tomatoes and basil."

  Scenario: Keep writing while the agent works
    When I tell the agent "Add chives" about the whole note
    And I add the line "And a watering can."
    Then the agent suggests a change
    When I press "Keep all"
    Then the note says "Tomatoes, basil and chives."
    And the note says "And a watering can."
