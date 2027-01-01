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
