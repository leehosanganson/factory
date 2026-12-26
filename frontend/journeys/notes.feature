Feature: Notes that people and agents write together
  Notes are the memory of a project. Everybody writes in the same page, and nothing is lost.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"
    And the note "Seeds to buy" that says "Tomatoes and basil."

  Scenario: Make words bold and link to another note
    When I add "Water every day" in bold
    And I add a link to the note "Welcome"
    Then the note shows "Water every day" in bold
    When I follow the link to "Welcome"
    Then "Welcome" is linked from "Seeds to buy"

  Scenario: Go back to an earlier version
    When I leave the note
    And I change the note "Seeds to buy" to "Only grass."
    And I leave the note
    And I bring back the version before the last change of "Seeds to buy"
    Then the note says "Tomatoes and basil."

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

  Scenario: Write in the same note at the same time
    Given "Sam" is on the team
    When "Sam" opens the note "Seeds to buy" in "Garden"
    Then I see that "Sam" is here
    When "Sam" adds the line "And a watering can."
    Then the note says "And a watering can."
    When I add the line "And a spade."
    Then "Sam" reads "And a spade." in the note

  Scenario: Put a picture in a note
    When I add the picture "Plan.png"
    Then the note shows the picture "Plan"
    And "Plan.png" is in Assets
