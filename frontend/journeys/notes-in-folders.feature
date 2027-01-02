Feature: Notes in a folder on a computer
  Notes that were started as a folder stay there. Agents suggest changes in their text.

  Background:
    Given a computer with the notes folder "Garden"
    And a Factory that is ready for work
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

  Scenario: The agent and I changed the same line
    When I leave the note
    Then the history of "Seeds to buy" has 2 versions
    When I open the project "Garden"
    And I ask for "Add chives to the seeds"
    Then the agent answers "I added chives."
    When I change the note "Seeds to buy" to "Tomatoes, basil and mint."
    Then the history of "Seeds to buy" has 3 versions
    When I open the Board
    And I keep what the agent did in "Add chives to the seeds"
    Then I read "Your pages changed while Factory was working"
    When I let the agent combine the changes
    Then the result says "Tomatoes, basil, chives and mint."
    And I can keep the combined changes
    And the note "Seeds to buy" in "Garden" says "Tomatoes, basil, chives and mint."

  Scenario: Decide again when the list of notes changes
    When I leave the note
    And I ask for "Write three planting notes"
    Then the agent answers "I wrote three planting notes."
    When I press "Keep 2 pages that can be kept"
    And I create the note "Beans" in another tab
    And I press "Yes, keep the 2 pages"
    Then the ticket says "The changes are different now. Review them again."
    When I press "Keep 1 page that can be kept"
    And I press "Yes, keep the 1 page"
    Then the ticket is done
    And the note "Peas" in "Garden" says "Sow in March."
