Feature: A project is ready the moment it is made
  A project holds notes, tickets and everything else. Nobody has to set up a folder first.

  Background:
    Given a Factory that is ready for work
    And I am signed in

  Scenario: Write a note in a new project
    When I make the project "Garden"
    And I write the note "Seeds to buy"
    Then "Garden" has the note "Seeds to buy"

  Scenario: Ask an agent from inside a project
    Given the projects "Garden" and "Kitchen"
    When I open the project "Garden"
    And I start a new ticket
    Then the new ticket is for "Garden"

  @phone
  Scenario: Come back the next day
    Given the project "Garden"
    When I sign out and come back the next day
    Then I see the Board
    And I can open the project "Garden"

  Scenario: Give a project a better name and picture
    Given the project "Garden"
    When I rename the project to "Allotment" and give it the picture "Plant"
    Then I can open the project "Allotment"

  Scenario: Keep the code and the notes of one plan together
    Given a computer with the code folder "website"
    And the project "Bakery"
    When I add the folder "website" to the project
    And I ask for "Write three ideas" about the folder "website"
    Then the agent answers "I wrote a note with three ideas."
    And the change waits for "website"
    And the agent was given the note "Welcome"
    And "Bakery" has the note "Welcome"
    And "Bakery" has the ticket "Write three ideas"

  Scenario: Take a project apart without losing anything
    Given a computer with the code folder "website"
    And the project "Bakery"
    When I add the folder "website" to the project
    And I delete the project "Bakery"
    Then I can open the project "website"
    And "Bakery" has the note "Welcome"
