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
    Then the history of "Seeds to buy" has 2 versions
    When I change the note "Seeds to buy" to "Only grass."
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

  @issue-981
  Scenario: Write in the same note at the same time
    Given "Sam" is on the team
    When "Sam" opens the note "Seeds to buy" in "Garden"
    Then I see that "Sam" is here
    When "Sam" adds the line "And a watering can."
    Then the note says "And a watering can."
    When I add the line "And a spade."
    Then "Sam" reads "And a spade." in the note

  Scenario: See who changed a note last
    Given "Sam" is on the team
    When "Sam" opens the note "Seeds to buy" in "Garden"
    And "Sam" adds the line "And a watering can."
    And "Sam" leaves the note
    Then I see that "Sam" updated the note, without loading the page again

  Scenario: Put a picture in a note
    When I add the picture "Plan.png"
    Then the note shows the picture "Plan"
    And opening the picture "Plan" shows when it changed
    And "Plan.png" is in Assets

  Scenario: Discuss a word in a note
    Given "Sam" is on the team
    When "Sam" opens the note "Seeds to buy" in "Garden"
    And I comment "Which kind?" on the word "Tomatoes"
    And "Sam" answers my comment with "The small red ones."
    Then I read the answer "The small red ones." beside the note
    When I resolve the comment
    Then no comment is open for "Sam"

  Scenario: Write down a decision and find it later
    When I mark the note as a decision
    And I leave the note
    And I look for decisions in Assets
    Then the list has "Seeds to buy" but not "Welcome"

  Scenario: Take my notes with me
    When I download the note as "Word (.docx)"
    Then I have the file "Seeds to buy.docx"
    When I download the note as "Markdown (.md)"
    Then I have the file "Seeds to buy.md" that says "Tomatoes and basil."

  Scenario: Keep writing without a connection
    When my connection is lost
    And I add the line "And a spade."
    Then the note shows "1 change waiting"
    When my connection is back
    And I press "Send"
    Then the note says "And a spade."
    And the note "Seeds to buy" in "Garden" still says "And a spade."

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
