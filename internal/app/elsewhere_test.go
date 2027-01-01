package app

import "testing"

// The tests of another name once more, for a folder that gets a place in another folder.

func TestADeletedFolderComesBackInOneThatGotAnotherNameElsewhere(t *testing.T) {
	alsoElsewhere(t, TestADeletedFolderComesBackInOneThatGotAnotherName)
}
func TestADiskThatStaysSilentElsewhere(t *testing.T) { alsoElsewhere(t, TestADiskThatStaysSilent) }
func TestAFolderGetsItsOldNameBackElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAFolderGetsItsOldNameBack)
}
func TestAListOfNamesThatCannotBeReadElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAListOfNamesThatCannotBeRead)
}
func TestARenameThatSaysItFailedElsewhere(t *testing.T) {
	alsoElsewhere(t, TestARenameThatSaysItFailed)
}
func TestAnEarlierSetupFromTheMiddleOfAMoveElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAnEarlierSetupFromTheMiddleOfAMove)
}
func TestPuttingBackThatStopsElsewhere(t *testing.T) { alsoElsewhere(t, TestPuttingBackThatStops) }
func TestTheMarkGoesAfterWhatIsWrittenElsewhere(t *testing.T) {
	alsoElsewhere(t, TestTheMarkGoesAfterWhatIsWritten)
}
func TestWhatAPhoneTookAwayCountsFirstElsewhere(t *testing.T) {
	alsoElsewhere(t, TestWhatAPhoneTookAwayCountsFirst)
}
func TestWhatIsInTheWayOfPuttingBackElsewhere(t *testing.T) {
	alsoElsewhere(t, TestWhatIsInTheWayOfPuttingBack)
}
func TestAForgottenMoveAlwaysEndsElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAForgottenMoveAlwaysEnds)
}
func TestAChangeWhileAMoveWaitsElsewhere(t *testing.T) { alsoElsewhere(t, TestAChangeWhileAMoveWaits) }
func TestAFileOpenInAMoveElsewhere(t *testing.T)       { alsoElsewhere(t, TestAFileOpenInAMove) }
func TestAFolderGetsAnotherNameElsewhere(t *testing.T) { alsoElsewhere(t, TestAFolderGetsAnotherName) }
func TestAFolderIsUnlinkedWhileAMoveWaitsElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAFolderIsUnlinkedWhileAMoveWaits)
}
func TestAFullDiskInAMoveElsewhere(t *testing.T)    { alsoElsewhere(t, TestAFullDiskInAMove) }
func TestAMessageInAMoveElsewhere(t *testing.T)     { alsoElsewhere(t, TestAMessageInAMove) }
func TestAMoveThatStopsElsewhere(t *testing.T)      { alsoElsewhere(t, TestAMoveThatStops) }
func TestAMoveThatStopsTwiceElsewhere(t *testing.T) { alsoElsewhere(t, TestAMoveThatStopsTwice) }
func TestAMoveThatStopsWhileItIsTakenBackElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAMoveThatStopsWhileItIsTakenBack)
}
func TestAMoveWaitsForTheServerElsewhere(t *testing.T) { alsoElsewhere(t, TestAMoveWaitsForTheServer) }
func TestANameThatComesInBetweenElsewhere(t *testing.T) {
	alsoElsewhere(t, TestANameThatComesInBetween)
}
func TestANarrowingInAMoveElsewhere(t *testing.T) { alsoElsewhere(t, TestANarrowingInAMove) }
func TestAProposalWhileAMoveWaitsElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAProposalWhileAMoveWaits)
}
func TestAServerThatForgotAMoveElsewhere(t *testing.T) { alsoElsewhere(t, TestAServerThatForgotAMove) }
func TestAnUpdateAndAMoveElsewhere(t *testing.T)       { alsoElsewhere(t, TestAnUpdateAndAMove) }
func TestAnotherFolderAtTheOldPlaceElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAnotherFolderAtTheOldPlace)
}
func TestTheDiskIsAwayInAMoveElsewhere(t *testing.T)  { alsoElsewhere(t, TestTheDiskIsAwayInAMove) }
func TestTheServerStopsInAMoveElsewhere(t *testing.T) { alsoElsewhere(t, TestTheServerStopsInAMove) }
func TestAMoveWithTwoComputersElsewhere(t *testing.T) { alsoElsewhere(t, TestAMoveWithTwoComputers) }
func TestTheOtherComputerHasItAgainElsewhere(t *testing.T) {
	alsoElsewhere(t, TestTheOtherComputerHasItAgain)
}
func TestAnOlderServerSaysNotWhatWasTakenAwayElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAnOlderServerSaysNotWhatWasTakenAway)
}
func TestNothingBeginsBeforeWhatWasTakenAwayElsewhere(t *testing.T) {
	alsoElsewhere(t, TestNothingBeginsBeforeWhatWasTakenAway)
}
func TestWhatCouldNotBeKeptComesAgainElsewhere(t *testing.T) {
	alsoElsewhere(t, TestWhatCouldNotBeKeptComesAgain)
}

// The outermost linked folder that goes into another one, and comes out of it again. The server has another
// name for it then.
func TestAFolderGetsItsOldNameBackFromInside(t *testing.T) {
	alsoInside(t, TestAFolderGetsItsOldNameBack)
}
func TestPuttingBackThatStopsFromInside(t *testing.T) { alsoInside(t, TestPuttingBackThatStops) }
func TestWhatIsInTheWayOfPuttingBackFromInside(t *testing.T) {
	alsoInside(t, TestWhatIsInTheWayOfPuttingBack)
}
func TestAddedFilesGoAlongWithAFolderElsewhere(t *testing.T) {
	alsoElsewhere(t, TestAddedFilesGoAlongWithAFolder)
}
