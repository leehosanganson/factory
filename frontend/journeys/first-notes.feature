Feature: Write before an agent is set up
  Notes are kept by Factory itself. Nobody has to connect a computer first.

  @phone @issue-981
  Scenario: Start notes on a new Factory
    Given I am signed in
    And no computer is connected
    When I open Assets
    And I start the notes "Garden"
    And I add the line "Water the basil every day."
    And I load the page again
    Then the note says "Water the basil every day."
    And the note is in "Garden"
    And "Garden" is in the list of projects
    When I open the Board
    And I find the note "Welcome" by the word "basil"
    Then the note says "Water the basil every day."

  @issue-981
  Scenario: Start a project on a new Factory
    Given I am signed in
    And no computer is connected
    And the project "Garden"
    And the note "Seeds to buy" that says "Tomatoes and basil."
    When I load the page again
    Then the note says "Tomatoes and basil."

  @phone @issue-981
  Scenario: Let an agent change notes that I wrote before
    Given I am signed in
    And no computer is connected
    And the project "Garden"
    And the note "Seeds to buy" that says "Tomatoes and basil."
    And a Factory that is ready for work
    When I load the page again
    And I leave the note
    And I ask for "Add chives"
    Then the agent answers "I added chives."
    When I keep the result
    Then the ticket is done
    And the note "Seeds to buy" in "Garden" says "Tomatoes, basil and chives."
    And the history of "Seeds to buy" has 3 versions
